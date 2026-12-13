package bradio

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"math/rand"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/itchyny/volume-go"

	"github.com/nlacasse/boss-radio/pkg/button"
	"github.com/nlacasse/boss-radio/pkg/events"
	"github.com/nlacasse/boss-radio/pkg/remote"
	"github.com/nlacasse/boss-radio/pkg/screen"
	"github.com/nlacasse/boss-radio/pkg/station"
	"github.com/nlacasse/boss-radio/pkg/web"
)

type state int

const (
	stateOff state = iota
	stateOn
)

type dialTurn int

var (
	dialTurnLeft  dialTurn = -1
	dialTurnRight dialTurn = 1
)

type fxMode struct {
	name   string
	filter string
}

var fxModes = []fxMode{
	{name: "CLEAN", filter: ""},
	{name: "SHORTWAVE", filter: "lavfi=[highpass=f=300,lowpass=f=3000,acrusher=bits=10:mode=log:aa=1]"},
	{name: "TAPE DECAY", filter: "lavfi=[vibrato=f=1.8:d=0.25,lowpass=f=4500]"},
	{name: "DUB FEEDBACK", filter: "lavfi=[aecho=0.8:0.65:320|640:0.45|0.3]"},
}

type BossRadio struct {
	// immutable
	btn    *button.Button
	remote *remote.Remote
	web    *web.Web
	scrn   *screen.Screen

	state     state
	cmd       *exec.Cmd
	stns      []station.Station
	stnIdx    int
	fxIdx     int
	curStatus station.Status
}

func NewBossRadio(stns []station.Station) (*BossRadio, error) {
	scrn, err := screen.New()
	if err != nil {
		return nil, fmt.Errorf("screen.New failed: %v", err)
	}

	return &BossRadio{
		btn:    button.New(),
		remote: remote.New(),
		web:    web.New(),
		scrn:   scrn,
		state:  stateOff,
		stns:   stns,
	}, nil

}

func (br *BossRadio) turnDial(dt dialTurn) error {
	br.stnIdx = (br.stnIdx + int(dt)) % len(br.stns)
	if br.stnIdx < 0 {
		br.stnIdx += len(br.stns)
	}
	if err := br.play(); err != nil {
		return err
	}
	br.updateStatus()
	return nil
}

func (br *BossRadio) selectStation(idx int) error {
	if idx < 0 || idx >= len(br.stns) {
		return nil
	}
	br.stnIdx = idx
	br.state = stateOn
	if err := br.play(); err != nil {
		return err
	}
	br.updateStatus()
	return nil
}

func (br *BossRadio) cycleFX() error {
	br.fxIdx = (br.fxIdx + 1) % len(fxModes)
	fx := fxModes[br.fxIdx]
	if br.state == stateOn {
		if err := br.play(); err != nil {
			return err
		}
	}
	br.scrn.ClearText()
	br.scrn.SetTextLine(2, "FX: "+fx.name)
	br.scrn.Draw()
	br.scrn.Freeze(350 * time.Millisecond)
	return nil
}

func (br *BossRadio) webStatus() web.Status {
	names := make([]string, len(br.stns))
	for i, s := range br.stns {
		names[i] = s.Name()
	}
	vol, err := volume.GetVolume()
	if err != nil {
		vol = -1
	}
	st := web.Status{
		Power:      br.state == stateOn,
		StationIdx: br.stnIdx,
		Volume:     vol,
		Stations:   names,
		FX:         fxModes[br.fxIdx].name,
	}
	if br.state == stateOn {
		st.Name = br.stns[br.stnIdx].Name()
		st.Status = br.curStatus
	}
	return st
}

func (br *BossRadio) turnVolume(delta int) error {
	if err := volume.IncreaseVolume(delta); err != nil {
		return err
	}

	// Flash new volume.
	vol, err := volume.GetVolume()
	if err != nil {
		return err
	}
	br.scrn.ClearText()
	br.scrn.SetTextLine(2, fmt.Sprintf("Volume: %d", vol))
	br.scrn.Draw()
	br.scrn.Freeze(250 * time.Millisecond)
	return nil
}

func (br *BossRadio) power() error {
	if br.state == stateOn {
		// Turning off.
		br.state = stateOff
		br.stop()
		return nil
	}

	// Turning on.
	br.state = stateOn
	if err := br.play(); err != nil {
		return err
	}
	br.updateStatus()
	return nil
}

func (br *BossRadio) isOff() bool {
	return br.state == stateOff
}

func (br *BossRadio) Run() error {
	eventCh := make(chan events.Event)
	webEventCh := make(chan events.Event)
	webSelectCh := make(chan int)
	webFXCh := make(chan struct{})
	webStatusCh := make(chan web.Status)
	if err := br.btn.Listen(eventCh); err != nil {
		return fmt.Errorf("Button.Listen failed: %w", err)
	}
	if err := br.remote.Listen(eventCh); err != nil {
		return fmt.Errorf("Remote.Listen failed: %w", err)
	}
	br.web.Update(br.webStatus())
	if err := br.web.ListenAndUpdate(webEventCh, webSelectCh, webFXCh, webStatusCh); err != nil {
		return fmt.Errorf("Web.Listen failed: %w", err)
	}
	defer br.stop()

	br.updateDisplay()

	// Tick every 30 seconds to update the status screen or clock.
	statusUpdateTicker := time.NewTicker(30 * time.Second)
	defer statusUpdateTicker.Stop()

	// Poll local Bluetooth AVRCP metadata more frequently when in Bluetooth mode.
	btStatusTicker := time.NewTicker(2 * time.Second)
	defer btStatusTicker.Stop()

	for {
		select {
		case ev := <-eventCh:
			log.Printf("got event %v", ev)
			if err := br.handleEvent(ev); err != nil {
				return err
			}
			br.web.Update(br.webStatus())

		case ev := <-webEventCh:
			log.Printf("got web event %v", ev)
			if err := br.handleEvent(ev); err != nil {
				return err
			}
			webStatusCh <- br.webStatus()

		case idx := <-webSelectCh:
			log.Printf("got web station select %d", idx)
			if err := br.selectStation(idx); err != nil {
				return err
			}
			webStatusCh <- br.webStatus()

		case <-webFXCh:
			log.Printf("got web FX cycle")
			if err := br.cycleFX(); err != nil {
				return err
			}
			webStatusCh <- br.webStatus()

		case <-btStatusTicker.C:
			if br.state == stateOn {
				if _, ok := br.stns[br.stnIdx].(*station.Bluetooth); ok {
					prev := br.curStatus
					br.curStatus = br.stns[br.stnIdx].Status()
					if br.curStatus != prev {
						br.web.Update(br.webStatus())
						br.updateDisplay()
					}
				}
			}
			continue

		case <-statusUpdateTicker.C:
			if br.state == stateOn {
				br.updateStatus()
			}
			br.web.Update(br.webStatus())
		}

		br.updateDisplay()
	}
}

func (br *BossRadio) handleEvent(ev events.Event) error {
	// Always handle power button (middle/play).
	if ev == events.ButtonCenter || ev == events.RemotePlay {
		return br.power()
	}

	// Ignore all other events if we are off.
	if br.isOff() {
		return nil
	}

	// Handle other events.
	switch ev {
	case events.ButtonLeft, events.RemoteLeft:
		return br.turnDial(dialTurnLeft)
	case events.ButtonRight, events.RemoteRight:
		return br.turnDial(dialTurnRight)
	case events.ButtonUp, events.RemoteUp:
		return br.turnVolume(5)
	case events.ButtonDown, events.RemoteDown:
		return br.turnVolume(-5)
	case events.RemoteMenu:
		// Noop for now.
		return nil
	case events.ButtonCenter, events.RemotePlay:
		// Already handled above.
		return nil
	default:
		return fmt.Errorf("unknown event: %v", ev)
	}
}

func (br *BossRadio) updateStatus() {
	log.Printf("update status")
	stn := br.stns[br.stnIdx]
	br.curStatus = stn.Status()
}

func (br *BossRadio) updateDisplay() {
	// Show main screen or clock.
	switch br.state {
	case stateOff:
		br.showClock()
	case stateOn:
		br.showStatus()
	default:
		panic(fmt.Sprintf("unknown state: %v", br.state))
	}

}

func (br *BossRadio) showStatus() {
	log.Printf("show status")
	stn := br.stns[br.stnIdx]
	namePad := (14 - len(stn.Name())) / 2
	if namePad < 0 {
		namePad = 0
	}
	br.scrn.SetText([6]string{
		strings.Repeat(" ", namePad) + stn.Name(),
		"",
		br.curStatus.Show,
		br.curStatus.Artist,
		br.curStatus.Track,
		br.curStatus.Album,
	})
	br.scrn.Draw()
}

func (br *BossRadio) showClock() {
	log.Printf("show clock")
	now := time.Now()
	br.scrn.ClearText()
	br.scrn.SetTextLine(1, "  "+now.Format("Jan 2 15:04"))
	//if ip := getIP(); len(ip) > 0 {
	//	br.scrn.SetTextLine(4, "  "+ip.String())
	//}
	br.scrn.Draw()
}

func playStaticBurst() {
	const (
		sampleRate = 22050
		numSamples = sampleRate * 240 / 1000 // 240ms
	)
	var buf bytes.Buffer
	buf.Grow(numSamples * 2)

	var lp, hp float64
	for i := 0; i < numSamples; i++ {
		white := rand.Float64()*2 - 1
		// Occasional analog crackle pop.
		if rand.Intn(400) == 0 {
			white *= 2.5
		}
		// Simple 1-pole bandpass for AM/shortwave static texture.
		lp += 0.35 * (white - lp)
		hp = 0.82 * (hp + lp - white*0.2)
		sample := lp - hp*0.4

		// Smooth fade-in and fade-out envelope.
		env := 1.0
		if i < 400 {
			env = float64(i) / 400.0
		} else if i > numSamples-900 {
			env = float64(numSamples-i) / 900.0
		}

		v := sample * env * 0.22
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		_ = binary.Write(&buf, binary.LittleEndian, int16(v*32767))
	}

	cmd := exec.Command("aplay", "-q", "-f", "S16_LE", "-r", "22050", "-c", "1")
	cmd.Stdin = &buf
	_ = cmd.Run()
}

func (br *BossRadio) play() error {
	stn := br.stns[br.stnIdx]
	br.stop()

	// Brief analog static burst + OLED snow while tuning.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		playStaticBurst()
	}()
	go func() {
		defer wg.Done()
		br.scrn.DrawStatic(4, 55*time.Millisecond)
	}()
	wg.Wait()

	cmd := stn.StreamCmd()
	if af := fxModes[br.fxIdx].filter; af != "" && filepath.Base(cmd.Path) == "mpv" {
		args := append([]string{"--af=" + af}, cmd.Args[1:]...)
		cmd = exec.Command(cmd.Path, args...)
	}
	br.cmd = cmd
	if err := br.cmd.Start(); err != nil {
		return err
	}

	// Flash new station logo for a moment.
	br.scrn.DrawImage(stn.Logo())
	br.scrn.Freeze(250 * time.Millisecond)
	return nil
}

func (br *BossRadio) stop() {
	if br.cmd == nil {
		return
	}
	if br.cmd.Process != nil {
		_ = br.cmd.Process.Kill()
	}
	_ = br.cmd.Wait()
	br.cmd = nil
}

func (br *BossRadio) Destroy() {
	br.stop()
	br.scrn.Clear()
}

// Get preferred outbound ip of this machine
func getIP() net.IP {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return nil
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)
	return localAddr.IP
}
