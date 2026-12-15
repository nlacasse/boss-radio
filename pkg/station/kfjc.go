package station

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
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

//go:embed images/kfjc-devil.gif
var kfjcLogoBytes []byte

var (
	kfjcRowRe = regexp.MustCompile(`(?is)<tr>\s*<td[^>]*class="is-muted"[^>]*>(.*?)</td>\s*<td>\s*<b>(.*?)</b>(.*?)</td>\s*<td>(.*?)</td>`)
	kfjcTagRe = regexp.MustCompile(`<[^>]*>`)
)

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

var (
	_ Station          = (*Kfjc)(nil)
	_ PlaylistProvider = (*Kfjc)(nil)
)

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

func cleanHTMLText(s string) string {
	s = kfjcTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

func (kfjc *Kfjc) Playlist() (Playlist, error) {
	const pageURL = "https://kfjc.org/listen/playlist"
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(pageURL)
	if err != nil {
		return Playlist{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Playlist{}, err
	}

	matches := kfjcRowRe.FindAllSubmatch(body, -1)
	entries := make([]PlaylistEntry, 0, len(matches))
	// Reverse so newest track is first.
	for i := len(matches) - 1; i >= 0; i-- {
		m := matches[i]
		entry := PlaylistEntry{
			Time:   cleanHTMLText(string(m[1])),
			Artist: cleanHTMLText(string(m[2])),
			Track:  cleanHTMLText(string(m[3])),
			Album:  cleanHTMLText(string(m[4])),
		}
		if entry.Artist != "" || entry.Track != "" {
			entries = append(entries, entry)
		}
	}

	return Playlist{
		Show:    kfjc.Status().Show,
		URL:     pageURL,
		Entries: entries,
	}, nil
}
