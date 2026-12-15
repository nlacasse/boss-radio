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
	"sync"
	"time"

	"golang.org/x/text/encoding/ianaindex"
)

//go:embed images/wmbr.gif
var wmbrLogoBytes []byte

var (
	wmbrNonASCIIRe = regexp.MustCompile(`[[:^ascii:]]`)
	wmbrRecentRe   = regexp.MustCompile(`(?is)<(?:p|div)[^>]*class=["']?recent["']?[^>]*>(.*?)</(?:p|div)>`)
	wmbrTagRe      = regexp.MustCompile(`<[^>]*>`)
	wmbrTimeRe     = regexp.MustCompile(`(?i)^\d{1,2}:\d{2}\s*(?:am|pm|a|p)?\s*[-:]?\s*`)
	wmbrTBEntryRe  = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*col-xs-9[^"]*col-Time[^"]*"[^>]*fulltime="[^"]*"[^>]*>(.*?)</div>.*?<div[^>]*class="[^"]*col-xs-9[^"]*col-Artist[^"]*"[^>]*>(.*?)</div>.*?<div[^>]*class="[^"]*col-xs-9[^"]*col-Song[^"]*"[^>]*>(.*?)</div>.*?<div[^>]*class="[^"]*col-xs-9[^"]*col-Album[^"]*"[^>]*>(.*?)</div>`)
	wmbrArchRowRe  = regexp.MustCompile(`(?is)<tr[^>]*>\s*<td[^>]*>(.*?)</td>\s*<td[^>]*>(.*?)</td>\s*<td[^>]*>(.*?)</td>\s*</tr>`)
	wmbrM3URe      = regexp.MustCompile(`(?i)href="(https?://wmbr\.org/m3u/[^"]+\.m3u)"`)
	wmbrArchPLRe   = regexp.MustCompile(`(?i)href="(https?://track-blaster\.com/wmbr/playlist\.php\?id=\d+)"`)
)

type wmbrInfo struct {
	XMLName   xml.Name `xml:"wmbrinfo"`
	Showname  string   `xml:"showname_ascii"`
	Showhosts string   `xml:"showhosts_ascii"`
	Temp      string   `xml:"temp"`
	Weather   string   `xml:"wx"`
}

type wmbrDynamic struct {
	Plays string `xml:"wmbr_plays"`
}

type Wmbr struct {
	logo image.Image

	mu  sync.Mutex
	cmd *exec.Cmd
}

var (
	_ Station          = (*Wmbr)(nil)
	_ PlaylistProvider = (*Wmbr)(nil)
	_ ArchiveProvider  = (*Wmbr)(nil)
)

func NewWmbr() *Wmbr {
	logo, _, err := image.Decode(bytes.NewReader(wmbrLogoBytes))
	if err != nil {
		log.Fatalf("Could not decode WMBR logo: %v", err)
	}

	return &Wmbr{
		logo: logo,
	}
}

func (wmbr *Wmbr) Name() string {
	return "WMBR"
}

func (wmbr *Wmbr) Logo() image.Image {
	return wmbr.logo
}

func (wmbr *Wmbr) StreamCmd() *exec.Cmd {
	str := "http://wmbr.org:8000/hi"
	return exec.Command("mpv", "-no-video", str)
}

func fetchWmbrLatestPlay(client *http.Client) (artist, track string) {
	resp, err := client.Get("https://wmbr.org/dynamic.xml")
	if err != nil {
		log.Printf("wmbr dynamic.xml fetch failed: %v", err)
		return "", ""
	}
	defer resp.Body.Close()

	var dyn wmbrDynamic
	if err := xml.NewDecoder(resp.Body).Decode(&dyn); err != nil {
		log.Printf("wmbr dynamic.xml decode failed: %v", err)
		return "", ""
	}

	plays := strings.TrimSpace(dyn.Plays)
	if plays == "" || strings.Contains(strings.ToLower(plays), "no current playlist") {
		return "", ""
	}

	m := wmbrRecentRe.FindStringSubmatch(plays)
	if len(m) < 2 {
		return "", ""
	}

	text := wmbrTagRe.ReplaceAllString(m[1], " ")
	text = html.UnescapeString(text)
	text = strings.Join(strings.Fields(text), " ")
	text = strings.TrimSpace(wmbrTimeRe.ReplaceAllString(text, ""))
	if text == "" {
		return "", ""
	}

	if a, t, ok := strings.Cut(text, ":"); ok {
		return strings.TrimSpace(a), strings.TrimSpace(t)
	}
	if a, t, ok := strings.Cut(text, " - "); ok {
		return strings.TrimSpace(a), strings.TrimSpace(t)
	}
	return "", text
}

func (wmbr *Wmbr) Status() Status {
	var s Status

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://wmbr.org/cgi-bin/xmlinfo")
	if err != nil {
		s.Show = err.Error()
		return s
	}
	defer resp.Body.Close()

	var wi wmbrInfo
	decoder := xml.NewDecoder(resp.Body)
	decoder.CharsetReader = func(charset string, reader io.Reader) (io.Reader, error) {
		enc, err := ianaindex.IANA.Encoding(charset)
		if err != nil {
			return nil, fmt.Errorf("charset %s: %s", charset, err.Error())
		}
		if enc == nil {
			// Assume it's compatible with (a subset of) UTF-8 encoding
			// Bug: https://github.com/golang/go/issues/19421
			return reader, nil
		}
		return enc.NewDecoder().Reader(reader), nil
	}
	if err := decoder.Decode(&wi); err != nil {
		log.Print(err)
		s.Show = err.Error()
		return s
	}

	s.Show = strings.TrimSpace(wi.Showname)
	host := strings.TrimSpace(wi.Showhosts)

	if artist, track := fetchWmbrLatestPlay(client); artist != "" || track != "" {
		s.Artist = artist
		s.Track = track
		s.Album = host
		return s
	}

	s.Artist = host
	s.Track = strings.TrimSpace(wmbrNonASCIIRe.ReplaceAllLiteralString(wi.Temp, ""))
	s.Album = strings.TrimSpace(wi.Weather)
	return s
}

func fetchWmbrPlaylist(pageURL, showTitle string) (Playlist, error) {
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

	matches := wmbrTBEntryRe.FindAllSubmatch(body, -1)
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

func (wmbr *Wmbr) Playlist() (Playlist, error) {
	return fetchWmbrPlaylist("https://track-blaster.com/wmbr/playlist.php?date=latest", wmbr.Status().Show)
}

func (wmbr *Wmbr) Archives() ([]ArchiveShow, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://wmbr.org/cgi-bin/arch")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	rows := wmbrArchRowRe.FindAllSubmatch(body, -1)
	shows := make([]ArchiveShow, 0, len(rows))
	for i, row := range rows {
		m3u := wmbrM3URe.FindSubmatch(row[3])
		if len(m3u) < 2 {
			continue
		}
		title := cleanHTMLText(string(row[1]))
		dateStr := cleanHTMLText(string(row[2]))
		plURL := ""
		if pm := wmbrArchPLRe.FindSubmatch(row[3]); len(pm) > 1 {
			plURL = strings.Replace(string(pm[1]), "http://", "https://", 1)
		}
		shows = append(shows, ArchiveShow{
			ID:          fmt.Sprintf("wmbr-%d", i),
			Title:       title,
			Date:        dateStr,
			StreamURLs:  []string{string(m3u[1])},
			PlaylistURL: plURL,
		})
		if len(shows) >= 40 {
			break
		}
	}
	return shows, nil
}

func (wmbr *Wmbr) ArchivePlaylist(show ArchiveShow) (Playlist, error) {
	if show.PlaylistURL == "" {
		return Playlist{Show: show.Title}, nil
	}
	return fetchWmbrPlaylist(show.PlaylistURL, show.Title)
}
