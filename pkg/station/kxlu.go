package station

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"html"
	"image"
	_ "image/gif"
	"io"
	"log"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

//go:embed images/kxlu.gif
var kxluLogoBytes []byte

var (
	kxluShowRe = regexp.MustCompile(`(?s)<h3[^>]*class="show-title"[^>]*>.*?<a[^>]*>(.*?)</a>`)
	kxluSpinRe = regexp.MustCompile(`class="spin-item"[^>]*data-spin="([^"]+)"`)
)

type kxluSpin struct {
	Artist  string `json:"a"`
	Song    string `json:"s"`
	Release string `json:"r"`
}

type Kxlu struct {
	logo image.Image
}

var _ Station = (*Kxlu)(nil)

func NewKxlu() *Kxlu {
	logo, _, err := image.Decode(bytes.NewReader(kxluLogoBytes))
	if err != nil {
		log.Fatalf("Could not decode KXLU logo: %w", err)
	}

	return &Kxlu{
		logo: logo,
	}
}

func (kxlu *Kxlu) Name() string {
	return "KXLU"
}

func (kxlu *Kxlu) Logo() image.Image {
	return kxlu.logo
}

func (kxlu *Kxlu) StreamCmd() *exec.Cmd {
	str := "http://kxlu.streamguys1.com/kxlu-hi"
	return exec.Command("mpv", "-no-video", str)
}

func (kxlu *Kxlu) Status() Status {
	var s Status

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://spinitron.com/KXLU/")
	if err != nil {
		log.Printf("kxlu status fetch failed: %v", err)
		return s
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("kxlu status read failed: %v", err)
		return s
	}

	if m := kxluShowRe.FindSubmatch(body); len(m) > 1 {
		s.Show = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	if m := kxluSpinRe.FindSubmatch(body); len(m) > 1 {
		raw := html.UnescapeString(string(m[1]))
		var spin kxluSpin
		if err := json.Unmarshal([]byte(raw), &spin); err != nil {
			log.Printf("kxlu spin json unmarshal failed: %v", err)
		} else {
			s.Artist = strings.TrimSpace(spin.Artist)
			s.Track = strings.TrimSpace(spin.Song)
			s.Album = strings.TrimSpace(spin.Release)
		}
	}

	return s
}
