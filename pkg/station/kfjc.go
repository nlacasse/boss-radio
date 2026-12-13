package station

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

//go:embed images/kfjc-devil.gif
var kfjcLogoBytes []byte

type kfjcStatus struct {
	ProgramName string `json:"program_name"`
	AirName     string `json:"air_name"`
	Album       string `json:"album"`
	Artist      string `json:"artist"`
	TrackTitle  string `json:"track_title"`
}

type Kfjc struct {
	logo image.Image
}

var _ Station = (*Kfjc)(nil)

func NewKfjc() *Kfjc {
	logo, _, err := image.Decode(bytes.NewReader(kfjcLogoBytes))
	if err != nil {
		log.Fatalf("Could not decode KFJC logo: %w", err)
	}

	return &Kfjc{
		logo: logo,
	}
}

func (kfjc *Kfjc) Name() string {
	return "KFJC"
}

func (kfjc *Kfjc) Logo() image.Image {
	return kfjc.logo
}

func (kfjc *Kfjc) StreamCmd() *exec.Cmd {
	str := "http://netcast.kfjc.org/kfjc-320k-aac"
	return exec.Command("mpv", "-no-video", str)
}

func (kfjc *Kfjc) Status() Status {
	var s Status

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://kfjc.org/api/playlists/current.php")
	if err != nil {
		s.Show = err.Error()
		return s
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		s.Show = err.Error()
		return s
	}

	var ks kfjcStatus
	if err := json.Unmarshal(body, &ks); err != nil {
		s.Show = err.Error()
		return s
	}

	prog := strings.TrimSpace(ks.ProgramName)
	air := strings.TrimSpace(ks.AirName)
	show := air
	if prog != "" && air != "" && prog != air {
		show = fmt.Sprintf("%s (%s)", prog, air)
	} else if prog != "" {
		show = prog
	}

	return Status{
		Show:   show,
		Album:  strings.TrimSpace(ks.Album),
		Artist: strings.TrimSpace(ks.Artist),
		Track:  strings.TrimSpace(ks.TrackTitle),
	}
}
