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
	kfjcRowRe      = regexp.MustCompile(`(?is)<tr>\s*<td[^>]*class="is-muted"[^>]*>(.*?)</td>\s*<td>\s*<b>(.*?)</b>(.*?)</td>\s*<td>(.*?)</td>`)
	kfjcTagRe      = regexp.MustCompile(`<[^>]*>`)
	kfjcArchParaRe = regexp.MustCompile(`(?is)<p>\s*<a[^>]*href="/player/#(\d+)"[^>]*>.*?<b>(.*?)</b>.*?href="(/listen/playlist\?i=\d+)"[^>]*>.*?</a>(.*?)</p>`)
	kfjcMP3Re      = regexp.MustCompile(`(?i)href="(https://kfjc\.org/archives/(\d{6})(\d{4})h_[^"]+\.mp3)"[^>]*>([^<]+)</a>`)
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
	_ ArchiveProvider  = (*Kfjc)(nil)
)

func NewKfjc() *Kfjc {
	logo, _, err := image.Decode(bytes.NewReader(kfjcLogoBytes))
	if err != nil {
		log.Fatalf("Could not decode KFJC logo: %v", err)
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

func fetchKfjcPlaylist(pageURL, showTitle string) (Playlist, error) {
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
		Show:    showTitle,
		URL:     pageURL,
		Entries: entries,
	}, nil
}

func (kfjc *Kfjc) Playlist() (Playlist, error) {
	return fetchKfjcPlaylist("https://kfjc.org/listen/playlist", kfjc.Status().Show)
}

func (kfjc *Kfjc) Archives() ([]ArchiveShow, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://kfjc.org/listen/archives")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	matches := kfjcArchParaRe.FindAllSubmatch(body, -1)
	shows := make([]ArchiveShow, 0, len(matches))
	for _, m := range matches {
		id := string(m[1])
		title := cleanHTMLText(string(m[2]))
		plPath := string(m[3])
		mp3Matches := kfjcMP3Re.FindAllSubmatch(m[4], -1)
		if len(mp3Matches) == 0 {
			continue
		}
		urls := make([]string, 0, len(mp3Matches))
		for _, mm := range mp3Matches {
			urls = append(urls, string(mm[1]))
		}
		dateStr := ""
		if t, err := time.Parse("060102", string(mp3Matches[0][2])); err == nil {
			dateStr = fmt.Sprintf("%s · %s", t.Format("Mon Jan 2"), strings.TrimSpace(string(mp3Matches[0][4])))
		}
		shows = append(shows, ArchiveShow{
			ID:          id,
			Title:       title,
			Date:        dateStr,
			StreamURLs:  urls,
			PlaylistURL: "https://kfjc.org" + plPath,
		})
		if len(shows) >= 40 {
			break
		}
	}
	return shows, nil
}

func (kfjc *Kfjc) ArchivePlaylist(show ArchiveShow) (Playlist, error) {
	if show.PlaylistURL == "" {
		return Playlist{Show: show.Title}, nil
	}
	return fetchKfjcPlaylist(show.PlaylistURL, show.Title)
}
