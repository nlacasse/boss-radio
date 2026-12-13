package station

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"image"
	_ "image/gif"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

//go:embed images/wfmu.gif
var wfmuLogoBytes []byte

type wfmuLive struct {
	Show   string `xml:"show"`
	Artist string `xml:"artist"`
	Title  string `xml:"title"`
	Album  string `xml:"album"`
}

type Wfmu struct {
	logo image.Image
}

var _ Station = (*Wfmu)(nil)

func NewWfmu() *Wfmu {
	logo, _, err := image.Decode(bytes.NewReader(wfmuLogoBytes))
	if err != nil {
		log.Fatalf("Could not decode WFMU logo: %w", err)
	}

	return &Wfmu{
		logo: logo,
	}
}

func (wfmu *Wfmu) Name() string {
	return "WFMU"
}

func (wfmu *Wfmu) Logo() image.Image {
	return wfmu.logo
}

func (wfmu *Wfmu) StreamCmd() *exec.Cmd {
	str := "http://stream0.wfmu.org/freeform-high.aac"
	return exec.Command("mpv", "-no-video", str)
}

func (wfmu *Wfmu) Status() Status {
	var s Status

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://wfmu.org/currentliveshows.php?xml=1")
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

	var live wfmuLive
	if err := xml.Unmarshal(body, &live); err != nil {
		s.Show = err.Error()
		return s
	}

	s.Show = strings.TrimSpace(live.Show)
	s.Artist = strings.TrimSpace(live.Artist)
	s.Track = strings.TrimSpace(live.Title)
	s.Album = strings.TrimSpace(live.Album)
	return s
}
