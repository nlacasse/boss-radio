package station

import (
	"bytes"
	_ "embed"
	"encoding/xml"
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

//go:embed images/wfmu.gif
var wfmuLogoBytes []byte

var (
	wfmuRowRe        = regexp.MustCompile(`(?is)<tr\s+id="drop_\d+"[^>]*>(.*?)</tr>`)
	wfmuArtistRe     = regexp.MustCompile(`(?is)<td[^>]*class="[^"]*col_artist[^"]*"[^>]*>(.*?)</td>`)
	wfmuTitleRe      = regexp.MustCompile(`(?is)<td[^>]*class="[^"]*col_song_title[^"]*"[^>]*>.*?<font[^>]*>(.*?)</font>`)
	wfmuAlbumRe      = regexp.MustCompile(`(?is)<td[^>]*class="[^"]*col_album_title[^"]*"[^>]*>(.*?)</td>`)
	wfmuProgramRe    = regexp.MustCompile(`(?is)<td[^>]*class="program"[^>]*>(.*?)</td>`)
	wfmuShowTitleRe  = regexp.MustCompile(`(?is)class="show-title-link"[^>]*>(.*?)</a>`)
	wfmuDJRe         = regexp.MustCompile(`(?is)<span[^>]*class="djs"[^>]*>(.*?)</span>`)
	wfmuArchLinkRe   = regexp.MustCompile(`(?is)<span[^>]*class="archive-link"[^>]*>\s*([^<:]+):.*?href="(/playlists/shows/(\d+))"[^>]*>.*?href="(/listen\.m3u\?[^"]+)"`)
)

type wfmuPlaylistRef struct {
	ID string `xml:"id,attr"`
}

type wfmuLive struct {
	Show     string          `xml:"show"`
	Artist   string          `xml:"artist"`
	Title    string          `xml:"title"`
	Album    string          `xml:"album"`
	Playlist wfmuPlaylistRef `xml:"playlist"`
}

type Wfmu struct {
	logo image.Image
}

var (
	_ Station          = (*Wfmu)(nil)
	_ PlaylistProvider = (*Wfmu)(nil)
	_ ArchiveProvider  = (*Wfmu)(nil)
)

func NewWfmu() *Wfmu {
	logo, _, err := image.Decode(bytes.NewReader(wfmuLogoBytes))
	if err != nil {
		log.Fatalf("Could not decode WFMU logo: %v", err)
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

func fetchWfmuLive(client *http.Client) (wfmuLive, error) {
	var live wfmuLive
	resp, err := client.Get("https://wfmu.org/currentliveshows.php?xml=1")
	if err != nil {
		return live, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return live, err
	}
	if err := xml.Unmarshal(body, &live); err != nil {
		return live, err
	}
	return live, nil
}

func (wfmu *Wfmu) Status() Status {
	var s Status

	client := &http.Client{Timeout: 10 * time.Second}
	live, err := fetchWfmuLive(client)
	if err != nil {
		s.Show = err.Error()
		return s
	}

	s.Show = strings.TrimSpace(live.Show)
	s.Artist = strings.TrimSpace(live.Artist)
	s.Track = strings.TrimSpace(live.Title)
	s.Album = strings.TrimSpace(live.Album)
	return s
}

func fetchWfmuPlaylist(pageURL, showTitle string) (Playlist, error) {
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

	rows := wfmuRowRe.FindAllSubmatch(body, -1)
	entries := make([]PlaylistEntry, 0, len(rows))
	// Reverse so newest track is first.
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i][1]
		var entry PlaylistEntry
		if m := wfmuArtistRe.FindSubmatch(row); len(m) > 1 {
			entry.Artist = cleanHTMLText(string(m[1]))
		}
		if m := wfmuTitleRe.FindSubmatch(row); len(m) > 1 {
			entry.Track = cleanHTMLText(string(m[1]))
		}
		if m := wfmuAlbumRe.FindSubmatch(row); len(m) > 1 {
			entry.Album = cleanHTMLText(string(m[1]))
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

func (wfmu *Wfmu) Playlist() (Playlist, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	live, err := fetchWfmuLive(client)
	if err != nil {
		return Playlist{}, err
	}
	id := strings.TrimSpace(live.Playlist.ID)
	if id == "" {
		return Playlist{Show: strings.TrimSpace(live.Show)}, nil
	}
	return fetchWfmuPlaylist(fmt.Sprintf("https://wfmu.org/playlists/shows/%s", id), strings.TrimSpace(live.Show))
}

func (wfmu *Wfmu) Archives() ([]ArchiveShow, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://wfmu.org/recentarchives.php")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	cells := wfmuProgramRe.FindAllSubmatch(body, -1)
	shows := make([]ArchiveShow, 0, len(cells))
	seen := make(map[string]bool)
	for _, cell := range cells {
		c := cell[1]
		am := wfmuArchLinkRe.FindSubmatch(c)
		if len(am) < 5 {
			continue
		}
		id := string(am[3])
		if seen[id] {
			continue
		}
		seen[id] = true

		title := ""
		if tm := wfmuShowTitleRe.FindSubmatch(c); len(tm) > 1 {
			title = cleanHTMLText(string(tm[1]))
		}
		if dm := wfmuDJRe.FindSubmatch(c); len(dm) > 1 {
			dj := cleanHTMLText(string(dm[1]))
			if dj != "" {
				if title != "" {
					title = title + " " + dj
				} else {
					title = dj
				}
			}
		}
		if title == "" {
			title = "WFMU Show #" + id
		}

		dateStr := cleanHTMLText(string(am[1]))
		plURL := "https://wfmu.org" + string(am[2])
		m3uURL := "https://wfmu.org" + html.UnescapeString(string(am[4]))

		shows = append(shows, ArchiveShow{
			ID:          id,
			Title:       title,
			Date:        dateStr,
			StreamURLs:  []string{m3uURL},
			PlaylistURL: plURL,
		})
		if len(shows) >= 40 {
			break
		}
	}
	return shows, nil
}

func (wfmu *Wfmu) ArchivePlaylist(show ArchiveShow) (Playlist, error) {
	if show.PlaylistURL == "" {
		return Playlist{Show: show.Title}, nil
	}
	return fetchWfmuPlaylist(show.PlaylistURL, show.Title)
}
