package station

import (
	"image"
	"os/exec"
)

var AllStations = []Station{
	NewKfjc(),
	NewKxlu(),
	NewWfmu(),
	NewWmbr(),
	NewNts1(),
	NewNts2(),
	NewAporee(),
	NewVoid(),
	NewBluetooth(),
}

type Station interface {
	Name() string

	Logo() image.Image

	StreamCmd() *exec.Cmd

	Status() Status
}

type Status struct {
	Show   string
	Album  string
	Artist string
	Track  string
}

type PlaylistEntry struct {
	Time   string `json:"time,omitempty"`
	Artist string `json:"artist,omitempty"`
	Track  string `json:"track,omitempty"`
	Album  string `json:"album,omitempty"`
}

type Playlist struct {
	Show    string          `json:"show,omitempty"`
	URL     string          `json:"url,omitempty"`
	Entries []PlaylistEntry `json:"entries"`
}

type PlaylistProvider interface {
	Playlist() (Playlist, error)
}

type ArchiveShow struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Date        string   `json:"date,omitempty"`
	StreamURLs  []string `json:"stream_urls"`
	PlaylistURL string   `json:"playlist_url,omitempty"`
}

type ArchiveProvider interface {
	Archives() ([]ArchiveShow, error)
	ArchivePlaylist(show ArchiveShow) (Playlist, error)
}
