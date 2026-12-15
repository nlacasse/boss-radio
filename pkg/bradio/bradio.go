package bradio

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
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

const mpvSocketPath = "/tmp/boss-radio-mpv.sock"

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

type fxDef struct {
	id     string
	name   string
	desc   string
	filter string
}

var fxDefs = []fxDef{
	{id: "shortwave", name: "SHORTWAVE", desc: "320Hz–2.8kHz AM bandpass", filter: "highpass=f=320,lowpass=f=2800"},
	{id: "bitcrush", name: "BITCRUSH", desc: "8-bit lo-fi digital grit", filter: "acrusher=bits=8:mode=log:aa=1:samples=3"},
	{id: "tape", name: "TAPE DECAY", desc: "warped cassette wow & flutter", filter: "vibrato=f=1.8:d=0.25,lowpass=f=4500"},
	{id: "echo", name: "DUB ECHO", desc: "cavernous tape feedback delay", filter: "aecho=0.8:0.65:320|640:0.42|0.28"},
	{id: "phaser", name: "PHASER", desc: "swirling analog phase shift", filter: "aphaser=in_gain=0.6:out_gain=0.7:delay=3.0:decay=0.5:speed=0.5:type=t"},
	{id: "flanger", name: "FLANGER", desc: "metallic jet comb feedback", filter: "flanger=delay=4:depth=3:regen=40:width=75:speed=0.4"},
	{id: "tremolo", name: "TREMOLO", desc: "pulsing chopper modulation", filter: "tremolo=f=4.5:d=0.7"},
	{id: "bass", name: "SUB BASS", desc: "blown-speaker low-end boost", filter: "bass=g=8:f=95:w=0.6"},
}

type BossRadio struct {
	// immutable
	btn    *button.Button
	remote *remote.Remote
	web    *web.Web
	scrn   *screen.Screen

	stnMu         sync.RWMutex
	state         state
	cmd           *exec.Cmd
	stns          []station.Station
	stnIdx        int
	fxEnabled     map[string]bool
	activeArchive *station.ArchiveShow
	curStatus     station.Status
}

func NewBossRadio(stns []station.Station) (*BossRadio, error) {
	scrn, err := screen.New()
	if err != nil {
		return nil, fmt.Errorf("screen.New failed: %v", err)
	}

	return &BossRadio{
		btn:       button.New(),
		remote:    remote.New(),
		web:       web.New(),
		scrn:      scrn,
		state:     stateOff,
		stns:      stns,
		fxEnabled: make(map[string]bool),
	}, nil
}

func mpvIPC(cmd ...interface{}) (interface{}, error) {
	conn, err := net.DialTimeout("unix", mpvSocketPath, time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))

	payload, err := json.Marshal(map[string]interface{}{"command": cmd})
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		return nil, err
	}

	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		var resp struct {
			Data  interface{} `json:"data"`
			Error string      `json:"error"`
			Event string      `json:"event"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			continue
		}
		if resp.Event != "" {
			continue
		}
		if resp.Error != "" && resp.Error != "success" {
			return nil, fmt.Errorf("mpv ipc: %s", resp.Error)
		}
		return resp.Data, nil
	}
	return nil, fmt.Errorf("mpv ipc: no response")
}

func (br *BossRadio) turnDial(dt dialTurn) error {
	br.stnMu.Lock()
	br.stnIdx = (br.stnIdx + int(dt)) % len(br.stns)
	if br.stnIdx < 0 {
		br.stnIdx += len(br.stns)
	}
	br.activeArchive = nil
	br.stnMu.Unlock()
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
	br.stnMu.Lock()
	br.stnIdx = idx
	br.state = stateOn
	br.activeArchive = nil
	br.stnMu.Unlock()
	if err := br.play(); err != nil {
		return err
	}
	br.updateStatus()
	return nil
}

func (br *BossRadio) playArchive(show station.ArchiveShow) error {
	if len(show.StreamURLs) == 0 {
		return fmt.Errorf("archive show has no stream URLs")
	}
	s := show
	br.stnMu.Lock()
	br.state = stateOn
	br.activeArchive = &s
	br.stnMu.Unlock()

	br.curStatus = station.Status{
		Show:   "ARCHIVE",
		Artist: show.Title,
		Track:  show.Date,
	}
	return br.play()
}

func (br *BossRadio) returnToLive() error {
	br.stnMu.Lock()
	br.activeArchive = nil
	isOn := br.state == stateOn
	br.stnMu.Unlock()
	if !isOn {
		return nil
	}
	if err := br.play(); err != nil {
		return err
	}
	br.updateStatus()
	return nil
}

func (br *BossRadio) handleArchiveCtrl(ctrl web.ArchiveControl) {
	br.stnMu.RLock()
	hasArch := br.activeArchive != nil
	br.stnMu.RUnlock()
	if !hasArch {
		return
	}
	switch ctrl.Cmd {
	case "pause":
		if _, err := mpvIPC("cycle", "pause"); err != nil {
			log.Printf("mpv pause failed: %v", err)
		}
	case "seek":
		if _, err := mpvIPC("seek", ctrl.Seconds, "relative"); err != nil {
			log.Printf("mpv seek failed: %v", err)
		}
	}
}

func (br *BossRadio) currentStation() (station.Station, *station.ArchiveShow, bool) {
	br.stnMu.RLock()
	defer br.stnMu.RUnlock()
	if br.state != stateOn || br.stnIdx < 0 || br.stnIdx >= len(br.stns) {
		return nil, nil, false
	}
	var archCopy *station.ArchiveShow
	if br.activeArchive != nil {
		c := *br.activeArchive
		archCopy = &c
	}
	return br.stns[br.stnIdx], archCopy, true
}

func (br *BossRadio) activeFilter() string {
	var parts []string
	for _, fx := range fxDefs {
		if br.fxEnabled[fx.id] {
			parts = append(parts, fx.filter)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "lavfi=[" + strings.Join(parts, ",") + "]"
}

func (br *BossRadio) fxSummary() string {
	var active []string
	for _, fx := range fxDefs {
		if br.fxEnabled[fx.id] {
			active = append(active, fx.name)
		}
	}
	switch len(active) {
	case 0:
		return "CLEAN"
	case 1:
		return active[0]
	default:
		return fmt.Sprintf("%d ON", len(active))
	}
}

func (br *BossRadio) applyFX(id string) error {
	if id == "" {
		for k := range br.fxEnabled {
			delete(br.fxEnabled, k)
		}
	} else {
		valid := false
		for _, fx := range fxDefs {
			if fx.id == id {
				valid = true
				break
			}
		}
		if !valid {
			return nil
		}
		br.fxEnabled[id] = !br.fxEnabled[id]
	}

	if br.state == stateOn {
		// Try live zero-dropout mpv IPC filter update first; fall back to restart.
		if _, err := mpvIPC("set_property", "af", br.activeFilter()); err != nil {
			if err := br.play(); err != nil {
				return err
			}
		}
	}

	br.scrn.ClearText()
	br.scrn.SetTextLine(2, "FX: "+br.fxSummary())
	br.scrn.Draw()
	br.scrn.Freeze(350 * time.Millisecond)
	return nil
}

func (br *BossRadio) webStatus() web.Status {
	br.stnMu.RLock()
	stOn := br.state == stateOn
	idx := br.stnIdx
	arch := br.activeArchive
	br.stnMu.RUnlock()

	names := make([]string, len(br.stns))
	for i, s := range br.stns {
		names[i] = s.Name()
	}
	vol, err := volume.GetVolume()
	if err != nil {
		vol = -1
	}

	fxList := make([]web.FXOption, len(fxDefs))
	for i, fx := range fxDefs {
		fxList[i] = web.FXOption{
			ID:      fx.id,
			Name:    fx.name,
			Desc:    fx.desc,
			Enabled: br.fxEnabled[fx.id],
		}
	}

	stn := br.stns[idx]
	_, hasPlaylist := stn.(station.PlaylistProvider)
	_, hasArchive := stn.(station.ArchiveProvider)

	st := web.Status{
		Power:       stOn,
		StationIdx:  idx,
		Volume:      vol,
		Stations:    names,
		FX:          br.fxSummary(),
		FXList:      fxList,
		HasPlaylist: hasPlaylist,
		HasArchive:  hasArchive,
	}
	if stOn {
		st.Name = stn.Name()
		st.Status = br.curStatus
		if arch != nil {
			st.ArchiveTitle = arch.Title
			st.HasPlaylist = arch.PlaylistURL != ""
			if p, err := mpvIPC("get_property", "pause"); err == nil {
				if pb, ok := p.(bool); ok {
					st.ArchivePaused = pb
				}
			}
			if pos, err := mpvIPC("get_property", "time-pos"); err == nil {
				if pf, ok := pos.(float64); ok && pf >= 0 {
					st.ArchivePos = int(pf)
				}
			}
			if dur, err := mpvIPC("get_property", "duration"); err == nil {
				if df, ok := dur.(float64); ok && df > 0 {
					st.ArchiveDur = int(df)
				}
			}
		}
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
		br.stnMu.Lock()
		br.state = stateOff
		br.activeArchive = nil
		br.stnMu.Unlock()
		br.stop()
		return nil
	}

	// Turning on.
	br.stnMu.Lock()
	br.state = stateOn
	br.activeArchive = nil
	br.stnMu.Unlock()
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
	webFXCh := make(chan string)
	webArchivePlayCh := make(chan station.ArchiveShow)
	webArchiveLiveCh := make(chan struct{})
	webArchiveCtrlCh := make(chan web.ArchiveControl)
	webStatusCh := make(chan web.Status)

	if err := br.btn.Listen(eventCh); err != nil {
		return fmt.Errorf("Button.Listen failed: %w", err)
	}
	if err := br.remote.Listen(eventCh); err != nil {
		return fmt.Errorf("Remote.Listen failed: %w", err)
	}

	br.web.Update(br.webStatus())

	playlistFn := func() (station.Playlist, error) {
		stn, arch, on := br.currentStation()
		if !on {
			return station.Playlist{}, fmt.Errorf("radio is off")
		}
		if arch != nil {
			ap, ok := stn.(station.ArchiveProvider)
			if !ok || arch.PlaylistURL == "" {
				return station.Playlist{}, fmt.Errorf("no playlist for this archive")
			}
			return ap.ArchivePlaylist(*arch)
		}
		pp, ok := stn.(station.PlaylistProvider)
		if !ok {
			return station.Playlist{}, fmt.Errorf("%s does not support playlists", stn.Name())
		}
		return pp.Playlist()
	}

	archivesFn := func() ([]station.ArchiveShow, error) {
		stn, _, on := br.currentStation()
		if !on {
			return nil, fmt.Errorf("radio is off")
		}
		ap, ok := stn.(station.ArchiveProvider)
		if !ok {
			return nil, fmt.Errorf("%s does not support archives", stn.Name())
		}
		return ap.Archives()
	}

	hooks := web.Hooks{
		EventCh:       webEventCh,
		SelectCh:      webSelectCh,
		FXCh:          webFXCh,
		ArchivePlayCh: webArchivePlayCh,
		ArchiveLiveCh: webArchiveLiveCh,
		ArchiveCtrlCh: webArchiveCtrlCh,
		StatusCh:      webStatusCh,
		PlaylistFn:    playlistFn,
		ArchivesFn:    archivesFn,
	}
	if err := br.web.ListenAndUpdate(hooks); err != nil {
		return fmt.Errorf("Web.Listen failed: %w", err)
	}
	defer br.stop()

	br.updateDisplay()

	// Tick every 30 seconds to update the status screen or clock.
	statusUpdateTicker := time.NewTicker(30 * time.Second)
	defer statusUpdateTicker.Stop()

	// Poll local Bluetooth AVRCP metadata & archive playback position every 2s.
	fastTicker := time.NewTicker(2 * time.Second)
	defer fastTicker.Stop()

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

		case fxID := <-webFXCh:
			log.Printf("got web FX toggle %q", fxID)
			if err := br.applyFX(fxID); err != nil {
				return err
			}
			webStatusCh <- br.webStatus()

		case show := <-webArchivePlayCh:
			log.Printf("got web archive play %q", show.Title)
			if err := br.playArchive(show); err != nil {
				log.Printf("playArchive failed: %v", err)
			}
			webStatusCh <- br.webStatus()

		case <-webArchiveLiveCh:
			log.Printf("got web archive return to live")
			if err := br.returnToLive(); err != nil {
				return err
			}
			webStatusCh <- br.webStatus()

		case ctrl := <-webArchiveCtrlCh:
			log.Printf("got web archive ctrl %+v", ctrl)
			br.handleArchiveCtrl(ctrl)
			webStatusCh <- br.webStatus()

		case <-fastTicker.C:
			if br.state == stateOn {
				if br.activeArchive != nil {
					br.web.Update(br.webStatus())
				} else if _, ok := br.stns[br.stnIdx].(*station.Bluetooth); ok {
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
			if br.state == stateOn && br.activeArchive == nil {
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

func (br *BossRadio) play() error {
	stn := br.stns[br.stnIdx]
	br.stop()

	var cmd *exec.Cmd
	af := br.activeFilter()
	if br.activeArchive != nil {
		_ = os.Remove(mpvSocketPath)
		args := []string{"--no-video", "--input-ipc-server=" + mpvSocketPath}
		if af != "" {
			args = append(args, "--af="+af)
		}
		args = append(args, br.activeArchive.StreamURLs...)
		cmd = exec.Command("mpv", args...)
	} else {
		cmd = stn.StreamCmd()
		if filepath.Base(cmd.Path) == "mpv" {
			_ = os.Remove(mpvSocketPath)
			args := []string{"--input-ipc-server=" + mpvSocketPath}
			if af != "" {
				args = append(args, "--af="+af)
			}
			args = append(args, cmd.Args[1:]...)
			cmd = exec.Command(cmd.Path, args...)
		}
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
	_ = os.Remove(mpvSocketPath)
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
