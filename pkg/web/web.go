package web

import (
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/nlacasse/boss-radio/pkg/events"
	"github.com/nlacasse/boss-radio/pkg/station"
)

var evMap = map[string]events.Event{
	"prev":     events.ButtonLeft,
	"next":     events.ButtonRight,
	"vol_up":   events.ButtonUp,
	"vol_down": events.ButtonDown,
	"power":    events.ButtonCenter,
}

type FXOption struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Desc    string `json:"desc"`
	Enabled bool   `json:"enabled"`
}

type Status struct {
	Power         bool           `json:"power"`
	Name          string         `json:"name"`
	StationIdx    int            `json:"station_idx"`
	Status        station.Status `json:"status"`
	Volume        int            `json:"volume"`
	Stations      []string       `json:"stations"`
	FX            string         `json:"fx"`
	FXList        []FXOption     `json:"fx_list"`
	HasPlaylist   bool           `json:"has_playlist"`
	HasArchive    bool           `json:"has_archive"`
	ArchiveTitle  string         `json:"archive_title,omitempty"`
	ArchivePaused bool           `json:"archive_paused,omitempty"`
	ArchivePos    int            `json:"archive_pos,omitempty"`
	ArchiveDur    int            `json:"archive_dur,omitempty"`
}

type ArchiveControl struct {
	Cmd     string `json:"cmd"`
	Seconds int    `json:"seconds,omitempty"`
}

type Hooks struct {
	EventCh       chan<- events.Event
	SelectCh      chan<- int
	FXCh          chan<- string
	ArchivePlayCh chan<- station.ArchiveShow
	ArchiveLiveCh chan<- struct{}
	ArchiveCtrlCh chan<- ArchiveControl
	StatusCh      <-chan Status
	PlaylistFn    func() (station.Playlist, error)
	ArchivesFn    func() ([]station.ArchiveShow, error)
}

type Web struct {
	stMu   sync.RWMutex
	status Status

	// mu ensures that only one web handler is run at a time. It is not used
	// for data protection.
	mu sync.Mutex
}

func New() *Web {
	return &Web{}
}

func (w *Web) Update(status Status) {
	w.stMu.Lock()
	defer w.stMu.Unlock()
	w.status = status
}

func wantsJSON(req *http.Request) bool {
	return req.Header.Get("X-Requested-With") == "fetch" ||
		strings.Contains(req.Header.Get("Accept"), "application/json")
}

func writeJSON(res http.ResponseWriter, st Status) {
	res.Header().Set("Content-Type", "application/json")
	res.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(res).Encode(st); err != nil {
		log.Printf("JSON encode failed: %v", err)
	}
}

func (w *Web) ListenAndUpdate(h Hooks) error {
	t, err := template.New("FreqM0d").Parse(tpl)
	if err != nil {
		return err
	}

	http.HandleFunc("/", func(res http.ResponseWriter, _ *http.Request) {
		log.Printf("serving /")
		w.stMu.RLock()
		st := w.status
		w.stMu.RUnlock()
		if err := t.Execute(res, st); err != nil {
			log.Printf("Template failed: %v", err)
		}
	})

	http.HandleFunc("/api/status", func(res http.ResponseWriter, _ *http.Request) {
		w.stMu.RLock()
		st := w.status
		w.stMu.RUnlock()
		writeJSON(res, st)
	})

	http.HandleFunc("/api/playlist", func(res http.ResponseWriter, _ *http.Request) {
		res.Header().Set("Content-Type", "application/json")
		res.Header().Set("Cache-Control", "no-store")
		pl, err := h.PlaylistFn()
		if err != nil {
			res.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(res).Encode(map[string]string{"error": err.Error()})
			return
		}
		if err := json.NewEncoder(res).Encode(pl); err != nil {
			log.Printf("Playlist JSON encode failed: %v", err)
		}
	})

	http.HandleFunc("/api/archives", func(res http.ResponseWriter, _ *http.Request) {
		res.Header().Set("Content-Type", "application/json")
		res.Header().Set("Cache-Control", "no-store")
		shows, err := h.ArchivesFn()
		if err != nil {
			res.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(res).Encode(map[string]string{"error": err.Error()})
			return
		}
		if err := json.NewEncoder(res).Encode(shows); err != nil {
			log.Printf("Archives JSON encode failed: %v", err)
		}
	})

	http.HandleFunc("/api/archive/play", func(res http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			http.Error(res, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var show station.ArchiveShow
		if err := json.NewDecoder(req.Body).Decode(&show); err != nil {
			http.Error(res, "invalid archive payload", http.StatusBadRequest)
			return
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		log.Printf("serving /api/archive/play %q", show.Title)
		h.ArchivePlayCh <- show
		st := <-h.StatusCh
		w.stMu.Lock()
		w.status = st
		w.stMu.Unlock()
		writeJSON(res, st)
	})

	http.HandleFunc("/api/archive/live", func(res http.ResponseWriter, req *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		log.Printf("serving /api/archive/live")
		h.ArchiveLiveCh <- struct{}{}
		st := <-h.StatusCh
		w.stMu.Lock()
		w.status = st
		w.stMu.Unlock()
		writeJSON(res, st)
	})

	http.HandleFunc("/api/archive/ctrl", func(res http.ResponseWriter, req *http.Request) {
		var ctrl ArchiveControl
		if req.Method == http.MethodPost {
			if err := json.NewDecoder(req.Body).Decode(&ctrl); err != nil {
				http.Error(res, "invalid ctrl payload", http.StatusBadRequest)
				return
			}
		} else {
			ctrl.Cmd = req.URL.Query().Get("cmd")
			ctrl.Seconds, _ = strconv.Atoi(req.URL.Query().Get("s"))
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		h.ArchiveCtrlCh <- ctrl
		st := <-h.StatusCh
		w.stMu.Lock()
		w.status = st
		w.stMu.Unlock()
		writeJSON(res, st)
	})

	http.HandleFunc("/station", func(res http.ResponseWriter, req *http.Request) {
		idx, err := strconv.Atoi(req.URL.Query().Get("i"))
		if err != nil {
			http.Error(res, "invalid station index", http.StatusBadRequest)
			return
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		log.Printf("serving /station?i=%d", idx)
		h.SelectCh <- idx
		st := <-h.StatusCh
		w.stMu.Lock()
		w.status = st
		w.stMu.Unlock()
		if wantsJSON(req) {
			writeJSON(res, st)
			return
		}
		http.Redirect(res, req, "/", http.StatusTemporaryRedirect)
	})

	http.HandleFunc("/api/fx/toggle", func(res http.ResponseWriter, req *http.Request) {
		var body struct {
			ID string `json:"id"`
		}
		if req.Method == http.MethodPost {
			_ = json.NewDecoder(req.Body).Decode(&body)
		} else {
			body.ID = req.URL.Query().Get("id")
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		log.Printf("serving /api/fx/toggle %q", body.ID)
		h.FXCh <- body.ID
		st := <-h.StatusCh
		w.stMu.Lock()
		w.status = st
		w.stMu.Unlock()
		writeJSON(res, st)
	})

	http.HandleFunc("/api/fx/clear", func(res http.ResponseWriter, req *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		log.Printf("serving /api/fx/clear")
		h.FXCh <- ""
		st := <-h.StatusCh
		w.stMu.Lock()
		w.status = st
		w.stMu.Unlock()
		writeJSON(res, st)
	})

	for str, ev := range evMap {
		sstr := str
		sev := ev
		http.HandleFunc("/"+str, func(res http.ResponseWriter, req *http.Request) {
			w.mu.Lock()
			defer w.mu.Unlock()
			log.Printf("serving /%s", sstr)
			h.EventCh <- sev
			// Wait for return event.
			st := <-h.StatusCh
			w.stMu.Lock()
			w.status = st
			w.stMu.Unlock()
			if wantsJSON(req) {
				writeJSON(res, st)
				return
			}
			http.Redirect(res, req, "/", http.StatusTemporaryRedirect)
		})
	}

	go http.ListenAndServe(":8000", nil)

	return nil
}

const tpl = `<!DOCTYPE html>
<html lang="en">
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
	<meta name="theme-color" content="#070607">
	<title>FreqM0d</title>
	<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">
	<link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png">
	<link rel="icon" type="image/png" sizes="16x16" href="/favicon-16x16.png">
	<link rel="manifest" href="/site.webmanifest">
	<style>
		:root {
			--bg: #070607;
			--chassis-edge: rgba(140, 35, 35, 0.38);
			--sig: #ff2438;
			--sig-dim: #7a141d;
			--ash: #cfc5be;
			--ash-dim: #6e635e;
			--btn-top: rgba(28, 22, 23, 0.62);
			--btn-bot: rgba(10, 7, 8, 0.72);
		}

		* {
			box-sizing: border-box;
			-webkit-tap-highlight-color: transparent;
		}

		html, body {
			margin: 0;
			padding: 0;
			min-height: 100%;
			min-height: 100dvh;
			background-color: var(--bg);
			color: var(--ash);
			font-family: ui-monospace, "SFMono-Regular", Menlo, Consolas, "Liberation Mono", monospace;
			touch-action: manipulation;
		}

		body {
			background-image:
				radial-gradient(ellipse at center, rgba(10, 5, 6, 0.05) 0%, rgba(5, 3, 4, 0.52) 100%),
				url('/skullfreq.jpg');
			background-repeat: no-repeat;
			background-position: center center;
			background-attachment: fixed;
			background-size: cover;
			display: flex;
			align-items: center;
			justify-content: center;
			padding: max(8px, env(safe-area-inset-top)) 10px max(8px, env(safe-area-inset-bottom));
			position: relative;
			overflow-x: hidden;
		}

		/* Analog noise grain layer */
		body::before {
			content: "";
			position: fixed;
			inset: 0;
			pointer-events: none;
			opacity: 0.10;
			z-index: 0;
			background-image: url("data:image/svg+xml,%3Csvg viewBox='0 0 180 180' xmlns='http://www.w3.org/2000/svg'%3E%3Cfilter id='n'%3E%3CfeTurbulence type='fractalNoise' baseFrequency='0.85' numOctaves='3' stitchTiles='stitch'/%3E%3C/filter%3E%3Crect width='100%25' height='100%25' filter='url(%23n)' opacity='1'/%3E%3C/svg%3E");
		}

		/* Subtle CRT scanlines */
		body::after {
			content: "";
			position: fixed;
			inset: 0;
			pointer-events: none;
			z-index: 2;
			background: repeating-linear-gradient(
				0deg,
				rgba(0, 0, 0, 0.12) 0px,
				rgba(0, 0, 0, 0.12) 1px,
				transparent 1px,
				transparent 3px
			);
		}

		.remote {
			position: relative;
			z-index: 1;
			width: 100%;
			max-width: 390px;
			background:
				linear-gradient(165deg, rgba(28, 18, 19, 0.40) 0%, rgba(10, 8, 9, 0.50) 55%, rgba(20, 9, 10, 0.44) 100%);
			border: 1px solid var(--chassis-edge);
			box-shadow:
				0 24px 60px rgba(0, 0, 0, 0.72),
				inset 0 1px 0 rgba(255, 190, 180, 0.10),
				inset 0 0 24px rgba(0, 0, 0, 0.52);
			border-radius: 14px;
			padding: 12px 13px 13px;
			backdrop-filter: blur(1px);
			-webkit-backdrop-filter: blur(1px);
			display: flex;
			flex-direction: column;
			gap: 9px;
		}

		.header {
			display: flex;
			align-items: center;
			justify-content: space-between;
			border-bottom: 1px dashed rgba(255, 36, 56, 0.28);
			padding-bottom: 7px;
		}

		.brand {
			font-size: 0.95rem;
			font-weight: 700;
			letter-spacing: 0.24em;
			color: var(--ash);
			text-transform: uppercase;
			text-shadow:
				-1px 0 rgba(255, 36, 56, 0.75),
				1px 0 rgba(0, 255, 210, 0.22);
		}

		.led-wrap {
			display: flex;
			align-items: center;
			gap: 8px;
			font-size: 0.7rem;
			letter-spacing: 0.16em;
			color: var(--ash-dim);
			text-transform: uppercase;
		}

		.led {
			width: 10px;
			height: 10px;
			border-radius: 50%;
			background: #2b1819;
			border: 1px solid #4a2426;
			box-shadow: inset 0 1px 2px rgba(0, 0, 0, 0.8);
		}

		.led.on {
			background: var(--sig);
			border-color: #ff808b;
			box-shadow:
				0 0 8px var(--sig),
				0 0 18px rgba(255, 36, 56, 0.65);
			animation: flicker 4.2s infinite;
		}

		/* Signal / VFD display */
		.screen {
			position: relative;
			background:
				radial-gradient(ellipse at 50% 0%, rgba(255, 36, 56, 0.12), transparent 70%),
				rgba(5, 3, 4, 0.58);
			border: 1px solid rgba(255, 36, 56, 0.32);
			border-radius: 6px;
			padding: 10px 12px;
			min-height: 82px;
			display: flex;
			flex-direction: column;
			justify-content: center;
			gap: 3px;
			box-shadow:
				inset 0 0 22px rgba(0, 0, 0, 0.92),
				inset 0 0 6px rgba(255, 36, 56, 0.18);
			overflow: hidden;
		}

		.screen::after {
			content: "";
			position: absolute;
			inset: 0;
			pointer-events: none;
			background: repeating-linear-gradient(
				0deg,
				rgba(255, 36, 56, 0.04) 0px,
				rgba(255, 36, 56, 0.04) 1px,
				transparent 1px,
				transparent 3px
			);
		}

		.station-name {
			font-size: 1.35rem;
			font-weight: 800;
			letter-spacing: 0.08em;
			text-transform: uppercase;
			color: var(--sig);
			text-shadow:
				0 0 10px rgba(255, 36, 56, 0.6),
				-1.5px 0 rgba(255, 36, 56, 0.7),
				1.5px 0 rgba(0, 240, 220, 0.25);
			line-height: 1.12;
			word-break: break-word;
		}

		.meta {
			font-size: 0.84rem;
			color: var(--ash);
			opacity: 0.92;
			line-height: 1.25;
			word-break: break-word;
			text-shadow: 0 0 6px rgba(255, 36, 56, 0.22);
		}

		.meta.sub {
			font-size: 0.76rem;
			color: #a69993;
		}

		.standby {
			text-align: center;
			letter-spacing: 0.22em;
			font-size: 0.95rem;
			color: var(--sig-dim);
			text-transform: uppercase;
			text-shadow: 0 0 8px rgba(255, 36, 56, 0.2);
		}

		.standby small {
			display: block;
			margin-top: 6px;
			font-size: 0.7rem;
			color: var(--ash-dim);
			letter-spacing: 0.18em;
		}

		/* Volume meter */
		.vol-meter {
			display: flex;
			align-items: center;
			gap: 10px;
			font-size: 0.7rem;
			letter-spacing: 0.16em;
			color: var(--ash-dim);
		}

		.vol-track {
			flex: 1;
			height: 6px;
			background: rgba(8, 5, 6, 0.72);
			border: 1px solid rgba(255, 36, 56, 0.28);
			border-radius: 2px;
			overflow: hidden;
		}

		.vol-fill {
			height: 100%;
			background: linear-gradient(90deg, var(--sig-dim), var(--sig));
			box-shadow: 0 0 8px rgba(255, 36, 56, 0.65);
			transition: width 120ms ease;
		}

		.vol-val {
			min-width: 3.2em;
			text-align: right;
			color: var(--ash);
		}

		/* Quick station preset chips */
		.presets {
			display: grid;
			grid-template-columns: repeat(3, 1fr);
			gap: 5px;
		}

		.preset {
			display: flex;
			align-items: center;
			justify-content: center;
			text-align: center;
			text-decoration: none;
			min-height: 31px;
			padding: 3px 2px;
			font-size: 0.63rem;
			font-weight: 700;
			letter-spacing: 0.08em;
			text-transform: uppercase;
			color: var(--ash);
			background: rgba(16, 11, 12, 0.62);
			border: 1px solid rgba(190, 70, 58, 0.34);
			clip-path: polygon(
				4px 0%, 100% 0%, 100% calc(100% - 4px),
				calc(100% - 4px) 100%, 0% 100%, 0% 4px
			);
			user-select: none;
			-webkit-user-select: none;
			transition: border-color 80ms ease, background 80ms ease, color 80ms ease, box-shadow 80ms ease;
		}

		.preset.active {
			color: #fff;
			border-color: var(--sig);
			background: rgba(255, 36, 56, 0.28);
			box-shadow: 0 0 12px rgba(255, 36, 56, 0.45), inset 0 0 8px rgba(255, 36, 56, 0.3);
			text-shadow: -1px 0 var(--sig), 1px 0 rgba(0, 255, 220, 0.4);
		}

		.preset:active {
			transform: translateY(1px);
			border-color: var(--sig);
			background: rgba(255, 36, 56, 0.35);
		}

		/* Utility row: FX toggle + Playlist + Archive */
		.util-row {
			display: grid;
			grid-template-columns: 1.25fr 1fr 1fr;
			gap: 6px;
			margin-top: 7px;
		}

		.fx-btn {
			display: flex;
			align-items: center;
			justify-content: space-between;
			width: 100%;
			min-height: 34px;
			padding: 4px 8px;
			text-decoration: none;
			font-family: inherit;
			font-size: 0.68rem;
			font-weight: 700;
			letter-spacing: 0.13em;
			text-transform: uppercase;
			color: var(--ash);
			background: rgba(16, 11, 12, 0.64);
			border: 1px solid rgba(190, 70, 58, 0.38);
			clip-path: polygon(
				5px 0%, 100% 0%, 100% calc(100% - 5px),
				calc(100% - 5px) 100%, 0% 100%, 0% 5px
			);
			cursor: pointer;
			user-select: none;
			-webkit-user-select: none;
			transition: border-color 80ms ease, background 80ms ease, box-shadow 80ms ease, opacity 120ms ease;
		}

		.fx-btn .fx-tag {
			color: var(--ash-dim);
		}

		.fx-btn .fx-mode {
			color: var(--ash);
		}

		.fx-btn.engaged {
			border-color: var(--sig);
			background: rgba(255, 36, 56, 0.22);
			box-shadow: 0 0 14px rgba(255, 36, 56, 0.38), inset 0 0 10px rgba(255, 36, 56, 0.22);
		}

		.fx-btn.engaged .fx-mode {
			color: #fff;
			text-shadow: -1px 0 var(--sig), 1px 0 rgba(0, 255, 220, 0.5);
		}

		.fx-btn:active:not(:disabled) {
			transform: translateY(1px);
			border-color: var(--sig);
		}

		.pl-btn {
			justify-content: center;
			gap: 6px;
		}

		.pl-btn:disabled {
			opacity: 0.32;
			border-style: dashed;
			border-color: rgba(120, 90, 90, 0.35);
			color: var(--ash-dim);
			cursor: not-allowed;
			box-shadow: none;
		}

		/* Playlist drawer overlay */
		.pl-overlay {
			position: fixed;
			inset: 0;
			z-index: 20;
			background: rgba(4, 2, 3, 0.76);
			backdrop-filter: blur(4px);
			-webkit-backdrop-filter: blur(4px);
			display: flex;
			align-items: center;
			justify-content: center;
			padding: max(14px, env(safe-area-inset-top)) 14px max(14px, env(safe-area-inset-bottom));
		}

		.pl-panel {
			width: 100%;
			max-width: 420px;
			max-height: 82dvh;
			display: flex;
			flex-direction: column;
			background:
				linear-gradient(165deg, rgba(26, 15, 16, 0.92) 0%, rgba(8, 6, 7, 0.96) 100%);
			border: 1px solid rgba(255, 36, 56, 0.48);
			border-radius: 12px;
			box-shadow:
				0 24px 60px rgba(0, 0, 0, 0.9),
				0 0 24px rgba(255, 36, 56, 0.16),
				inset 0 0 24px rgba(0, 0, 0, 0.75);
			overflow: hidden;
		}

		.pl-head {
			display: flex;
			align-items: flex-start;
			justify-content: space-between;
			gap: 10px;
			padding: 14px 14px 10px;
			border-bottom: 1px dashed rgba(255, 36, 56, 0.32);
		}

		.pl-title {
			font-size: 0.85rem;
			font-weight: 800;
			letter-spacing: 0.18em;
			text-transform: uppercase;
			color: var(--sig);
			text-shadow: -1px 0 rgba(255, 36, 56, 0.7), 1px 0 rgba(0, 240, 220, 0.25);
		}

		.pl-show {
			margin-top: 3px;
			font-size: 0.74rem;
			color: var(--ash);
			opacity: 0.85;
			word-break: break-word;
		}

		.pl-actions {
			display: flex;
			align-items: center;
			gap: 6px;
			flex-shrink: 0;
		}

		.pl-icon-btn {
			display: inline-flex;
			align-items: center;
			justify-content: center;
			min-width: 32px;
			height: 32px;
			padding: 0 8px;
			font-family: inherit;
			font-size: 0.78rem;
			font-weight: 700;
			text-decoration: none;
			color: var(--ash);
			background: rgba(18, 12, 13, 0.85);
			border: 1px solid rgba(190, 70, 58, 0.42);
			border-radius: 4px;
			cursor: pointer;
		}

		.pl-icon-btn:active {
			border-color: var(--sig);
			color: #fff;
			background: rgba(255, 36, 56, 0.28);
		}

		.pl-list {
			flex: 1;
			overflow-y: auto;
			padding: 10px 14px 14px;
			display: flex;
			flex-direction: column;
			gap: 8px;
			-webkit-overflow-scrolling: touch;
		}

		.pl-item {
			padding: 9px 10px;
			background: rgba(14, 10, 11, 0.72);
			border-left: 2px solid rgba(190, 70, 58, 0.45);
			border-bottom: 1px solid rgba(255, 255, 255, 0.04);
		}

		.pl-item.now {
			border-left-color: var(--sig);
			background: rgba(255, 36, 56, 0.12);
			box-shadow: inset 0 0 12px rgba(255, 36, 56, 0.12);
		}

		.pl-row-top {
			display: flex;
			justify-content: space-between;
			align-items: baseline;
			gap: 8px;
		}

		.pl-artist {
			font-size: 0.84rem;
			font-weight: 700;
			color: #fff;
			word-break: break-word;
		}

		.pl-item.now .pl-artist {
			color: var(--sig);
			text-shadow: 0 0 8px rgba(255, 36, 56, 0.45);
		}

		.pl-time {
			font-size: 0.68rem;
			color: var(--ash-dim);
			white-space: nowrap;
			flex-shrink: 0;
		}

		.pl-track {
			margin-top: 2px;
			font-size: 0.8rem;
			color: var(--ash);
			word-break: break-word;
		}

		.pl-album {
			margin-top: 2px;
			font-size: 0.72rem;
			color: var(--ash-dim);
			word-break: break-word;
		}

		.pl-empty {
			padding: 28px 12px;
			text-align: center;
			font-size: 0.8rem;
			letter-spacing: 0.16em;
			color: var(--ash-dim);
			text-transform: uppercase;
		}

		/* Archive transport bar */
		.arch-bar {
			display: flex;
			flex-direction: column;
			gap: 6px;
			padding: 7px 8px;
			background: rgba(14, 7, 8, 0.72);
			border: 1px solid rgba(255, 36, 56, 0.42);
			border-radius: 6px;
			box-shadow: inset 0 0 14px rgba(255, 36, 56, 0.12);
		}

		.arch-bar-top {
			display: flex;
			align-items: center;
			justify-content: space-between;
			gap: 8px;
			font-size: 0.7rem;
			letter-spacing: 0.14em;
			text-transform: uppercase;
		}

		.arch-time {
			color: var(--ash);
			font-variant-numeric: tabular-nums;
		}

		.live-pill {
			display: inline-flex;
			align-items: center;
			gap: 5px;
			padding: 3px 8px;
			font-family: inherit;
			font-size: 0.66rem;
			font-weight: 800;
			letter-spacing: 0.16em;
			text-transform: uppercase;
			color: #fff;
			background: rgba(255, 36, 56, 0.28);
			border: 1px solid var(--sig);
			border-radius: 3px;
			cursor: pointer;
		}

		.live-pill:active {
			background: var(--sig);
		}

		.transport-row {
			display: grid;
			grid-template-columns: repeat(5, 1fr);
			gap: 6px;
		}

		.t-btn {
			display: flex;
			align-items: center;
			justify-content: center;
			min-height: 32px;
			font-family: inherit;
			font-size: 0.72rem;
			font-weight: 700;
			letter-spacing: 0.06em;
			color: var(--ash);
			background: linear-gradient(180deg, var(--btn-top) 0%, var(--btn-bot) 100%);
			border: 1px solid rgba(190, 70, 58, 0.42);
			clip-path: polygon(
				4px 0%, 100% 0%, 100% calc(100% - 4px),
				calc(100% - 4px) 100%, 0% 100%, 0% 4px
			);
			cursor: pointer;
			user-select: none;
			-webkit-user-select: none;
		}

		.t-btn.play-toggle {
			color: var(--sig);
			font-size: 0.95rem;
			border-color: rgba(255, 36, 56, 0.62);
		}

		.t-btn:active {
			transform: translateY(1px);
			border-color: var(--sig);
			color: #fff;
			background: rgba(255, 36, 56, 0.3);
		}

		.arch-item {
			width: 100%;
			text-align: left;
			font-family: inherit;
			cursor: pointer;
			border: none;
			border-left: 2px solid rgba(190, 70, 58, 0.45);
			border-bottom: 1px solid rgba(255, 255, 255, 0.04);
			padding: 10px;
			background: rgba(14, 10, 11, 0.72);
			color: var(--ash);
			transition: background 80ms ease, border-color 80ms ease;
		}

		.arch-item:hover,
		.arch-item:active {
			background: rgba(255, 36, 56, 0.16);
			border-left-color: var(--sig);
		}

		.arch-badges {
			display: flex;
			gap: 6px;
			margin-top: 4px;
			font-size: 0.62rem;
			letter-spacing: 0.12em;
			color: var(--ash-dim);
			text-transform: uppercase;
		}

		.arch-badge {
			padding: 1px 5px;
			border: 1px solid rgba(190, 70, 58, 0.35);
			border-radius: 2px;
		}

		/* FX pedalboard grid */
		.fx-grid {
			display: grid;
			grid-template-columns: repeat(2, 1fr);
			gap: 8px;
			padding: 12px 14px 14px;
			overflow-y: auto;
			-webkit-overflow-scrolling: touch;
		}

		.pedal {
			position: relative;
			display: flex;
			flex-direction: column;
			align-items: flex-start;
			gap: 4px;
			padding: 11px 10px 10px;
			text-align: left;
			font-family: inherit;
			color: var(--ash);
			background:
				linear-gradient(180deg, rgba(255, 255, 255, 0.03) 0%, transparent 45%),
				linear-gradient(180deg, rgba(26, 20, 21, 0.88) 0%, rgba(10, 7, 8, 0.94) 100%);
			border: 1px solid rgba(190, 70, 58, 0.38);
			clip-path: polygon(
				6px 0%, 100% 0%, 100% calc(100% - 6px),
				calc(100% - 6px) 100%, 0% 100%, 0% 6px
			);
			cursor: pointer;
			user-select: none;
			-webkit-user-select: none;
			transition: border-color 80ms ease, background 80ms ease, box-shadow 80ms ease, transform 60ms ease;
		}

		.pedal:active {
			transform: translateY(1px);
		}

		.pedal-head {
			width: 100%;
			display: flex;
			align-items: center;
			justify-content: space-between;
			gap: 6px;
		}

		.pedal-name {
			font-size: 0.74rem;
			font-weight: 800;
			letter-spacing: 0.12em;
			text-transform: uppercase;
			color: var(--ash);
		}

		.pedal-led {
			width: 8px;
			height: 8px;
			border-radius: 50%;
			flex-shrink: 0;
			background: #2b1819;
			border: 1px solid #4a2426;
		}

		.pedal-desc {
			font-size: 0.64rem;
			line-height: 1.25;
			color: var(--ash-dim);
		}

		.pedal.on {
			border-color: var(--sig);
			background:
				linear-gradient(180deg, rgba(255, 36, 56, 0.24) 0%, rgba(20, 6, 8, 0.94) 100%);
			box-shadow:
				0 0 16px rgba(255, 36, 56, 0.35),
				inset 0 0 12px rgba(255, 36, 56, 0.22);
		}

		.pedal.on .pedal-name {
			color: #fff;
			text-shadow: -1px 0 var(--sig), 1px 0 rgba(0, 255, 220, 0.45);
		}

		.pedal.on .pedal-led {
			background: var(--sig);
			border-color: #ff808b;
			box-shadow: 0 0 8px var(--sig), 0 0 14px rgba(255, 36, 56, 0.75);
		}

		.pedal.on .pedal-desc {
			color: #cfc5be;
		}

		/* Hardware button base */
		.btn {
			position: relative;
			display: flex;
			flex-direction: column;
			align-items: center;
			justify-content: center;
			gap: 4px;
			text-decoration: none;
			color: var(--ash);
			background:
				linear-gradient(180deg, rgba(255, 255, 255, 0.04) 0%, transparent 45%),
				linear-gradient(180deg, var(--btn-top) 0%, var(--btn-bot) 100%);
			border: 1px solid rgba(190, 70, 58, 0.42);
			clip-path: polygon(
				7px 0%, 100% 0%, 100% calc(100% - 7px),
				calc(100% - 7px) 100%, 0% 100%, 0% 7px
			);
			box-shadow:
				0 4px 0 #050304,
				0 6px 12px rgba(0, 0, 0, 0.75),
				inset 0 1px 0 rgba(255, 160, 150, 0.12),
				inset 0 -2px 6px rgba(0, 0, 0, 0.85);
			min-height: 54px;
			user-select: none;
			-webkit-user-select: none;
			transition: transform 60ms ease, box-shadow 80ms ease, border-color 80ms ease, color 80ms ease;
			overflow: hidden;
		}

		.btn::before {
			content: "";
			position: absolute;
			inset: 0;
			pointer-events: none;
			opacity: 0.18;
			background-image:
				repeating-linear-gradient(
					-35deg,
					transparent 0px,
					transparent 6px,
					rgba(255, 45, 60, 0.07) 6px,
					rgba(255, 45, 60, 0.07) 7px
				);
		}

		.btn .glyph {
			font-size: 1.2rem;
			line-height: 1;
			color: var(--sig);
			text-shadow:
				0 0 8px rgba(255, 36, 56, 0.45),
				-1px 0 rgba(255, 36, 56, 0.65),
				1px 0 rgba(0, 240, 220, 0.25);
		}

		.btn .label {
			font-size: 0.66rem;
			font-weight: 700;
			letter-spacing: 0.16em;
			text-transform: uppercase;
			color: var(--ash);
		}

		.btn:hover {
			border-color: rgba(255, 48, 66, 0.8);
			color: #fff;
		}

		.btn:active {
			transform: translateY(3px);
			border-color: var(--sig);
			background:
				linear-gradient(180deg, rgba(255, 36, 56, 0.26) 0%, rgba(25, 6, 8, 0.95) 100%);
			box-shadow:
				0 2px 0 #050304,
				0 0 22px rgba(255, 36, 56, 0.55),
				inset 0 0 14px rgba(255, 36, 56, 0.35);
		}

		.btn:active .glyph,
		.btn:active .label {
			color: #fff;
			text-shadow:
				-2px 0 #ff2438,
				2px 0 rgba(0, 255, 220, 0.65),
				0 0 12px #ff2438;
		}

		/* D-Pad Grid */
		.dpad {
			display: grid;
			grid-template-columns: repeat(3, 1fr);
			grid-template-rows: repeat(3, 56px);
			gap: 7px;
			padding: 0;
		}

		.dpad .vol-up   { grid-column: 2; grid-row: 1; }
		.dpad .prev     { grid-column: 1; grid-row: 2; }
		.dpad .hub      { grid-column: 2; grid-row: 2; }
		.dpad .next     { grid-column: 3; grid-row: 2; }
		.dpad .vol-down { grid-column: 2; grid-row: 3; }

		.hub {
			display: flex;
			flex-direction: column;
			align-items: center;
			justify-content: center;
			border-radius: 50%;
			margin: 6px;
			background: radial-gradient(circle, rgba(255, 36, 56, 0.14) 0%, rgba(8, 5, 6, 0.52) 70%);
			border: 1px dashed rgba(255, 36, 56, 0.3);
			color: var(--ash-dim);
			font-size: 0.62rem;
			letter-spacing: 0.14em;
			text-transform: uppercase;
			user-select: none;
		}

		.hub span {
			color: var(--sig);
			font-size: 0.8rem;
			opacity: 0.7;
		}

		/* Dedicated Power / Kill Switch */
		.power-row {
			padding-top: 4px;
			border-top: 1px dashed rgba(255, 36, 56, 0.25);
		}

		.btn-power {
			width: 100%;
			min-height: 46px;
			flex-direction: row;
			gap: 10px;
			border-color: rgba(255, 36, 56, 0.55);
			background:
				repeating-linear-gradient(
					-45deg,
					rgba(255, 36, 56, 0.08) 0px,
					rgba(255, 36, 56, 0.08) 8px,
					rgba(0, 0, 0, 0.25) 8px,
					rgba(0, 0, 0, 0.25) 16px
				),
				linear-gradient(180deg, rgba(36, 12, 15, 0.66) 0%, rgba(14, 5, 6, 0.74) 100%);
		}

		.btn-power.ignition {
			min-height: 82px;
			border-color: rgba(255, 36, 56, 0.75);
			box-shadow:
				0 5px 0 #050304,
				0 0 24px rgba(255, 36, 56, 0.22),
				inset 0 1px 0 rgba(255, 160, 150, 0.15);
		}

		.btn-power .label {
			font-size: 0.85rem;
			letter-spacing: 0.24em;
		}

		.hidden {
			display: none !important;
		}

		.remote.busy .screen {
			border-color: rgba(255, 36, 56, 0.7);
		}

		.screen.glitching {
			animation: screen-tear 280ms steps(2, end);
			box-shadow:
				inset 0 0 26px rgba(255, 36, 56, 0.32),
				0 0 18px rgba(255, 36, 56, 0.35);
		}

		.screen.glitching .station-name {
			text-shadow:
				-3px 0 #ff2438,
				3px 0 rgba(0, 255, 220, 0.7),
				0 0 14px rgba(255, 36, 56, 0.9);
		}

		@keyframes screen-tear {
			0%   { transform: skewX(0deg); }
			25%  { transform: skewX(-4deg) translateX(2px); }
			50%  { transform: skewX(3deg) translateX(-2px); }
			75%  { transform: skewX(-2deg) translateX(1px); }
			100% { transform: skewX(0deg); }
		}

		@keyframes flicker {
			0%, 19%, 21%, 63%, 65%, 100% { opacity: 1; }
			20%, 64% { opacity: 0.45; }
		}
	</style>
</head>
<body>
	<main class="remote" id="remote">
		<header class="header">
			<div class="brand">FREQ//M0D</div>
			<div class="led-wrap">
				<span id="led-text">{{if .Power}}SIGNAL{{else}}DEAD{{end}}</span>
				<span id="led" class="led{{if .Power}} on{{end}}"></span>
			</div>
		</header>

		<section class="screen" id="screen">
			{{if .Power}}
				<div class="station-name">{{.Name}}</div>
				{{if .Status.Show}}<div class="meta">{{.Status.Show}}</div>{{end}}
				{{if .Status.Artist}}<div class="meta">{{.Status.Artist}}</div>{{end}}
				{{if .Status.Track}}<div class="meta sub">{{.Status.Track}}</div>{{end}}
				{{if .Status.Album}}<div class="meta sub">{{.Status.Album}}</div>{{end}}
			{{else}}
				<div class="standby">
					// NO SIGNAL //
					<small>CARRIER DECAYED</small>
				</div>
			{{end}}
		</section>

		<div id="arch-bar" class="arch-bar{{if not .ArchiveTitle}} hidden{{end}}">
			<div class="arch-bar-top">
				<span class="arch-time" id="arch-time">00:00</span>
				<button type="button" class="live-pill" id="live-btn">&#9679; LIVE</button>
			</div>
			<div class="transport-row">
				<button type="button" class="t-btn" data-arch-seek="-300">&minus;5m</button>
				<button type="button" class="t-btn" data-arch-seek="-60">&minus;1m</button>
				<button type="button" class="t-btn play-toggle" id="arch-pause" aria-label="Pause or Resume">{{if .ArchivePaused}}&#9654;{{else}}&#10074;&#10074;{{end}}</button>
				<button type="button" class="t-btn" data-arch-seek="60">+1m</button>
				<button type="button" class="t-btn" data-arch-seek="300">+5m</button>
			</div>
		</div>

		<div id="on-controls"{{if not .Power}} class="hidden"{{end}}>
			<div class="vol-meter" id="vol-meter"{{if lt .Volume 0}} style="display:none"{{end}}>
				<span>GAIN</span>
				<div class="vol-track"><div class="vol-fill" id="vol-fill" style="width: {{.Volume}}%"></div></div>
				<span class="vol-val" id="vol-val">{{.Volume}}%</span>
			</div>

			<div class="presets" id="presets" style="margin-top: 8px;">
				{{range $i, $name := .Stations}}
					<a class="preset{{if eq $i $.StationIdx}} active{{end}}" href="/station?i={{$i}}" data-action="/station?i={{$i}}">{{$name}}</a>
				{{end}}
			</div>

			<div class="util-row">
				<button id="fx-btn" type="button" class="fx-btn{{if and .FX (ne .FX "CLEAN")}} engaged{{end}}" aria-label="Open Decay FX Rack">
					<span class="fx-tag">FX</span>
					<span class="fx-mode" id="fx-mode">{{if .FX}}{{.FX}}{{else}}CLEAN{{end}}</span>
				</button>
				<button id="playlist-btn" type="button" class="fx-btn pl-btn"{{if not .HasPlaylist}} disabled aria-disabled="true"{{end}} aria-label="Show Playlist">
					<span>&#9776;</span>
					<span>LIST</span>
				</button>
				<button id="archive-btn" type="button" class="fx-btn pl-btn{{if .ArchiveTitle}} engaged{{end}}"{{if not .HasArchive}} disabled aria-disabled="true"{{end}} aria-label="Show Archives">
					<span>&#10710;</span>
					<span>ARCH</span>
				</button>
			</div>

			<nav class="dpad" aria-label="Radio Controls" style="margin-top: 8px;">
				<a class="btn vol-up" href="/vol_up" data-action="/vol_up" aria-label="Volume Up">
					<span class="glyph">&#9650;</span>
					<span class="label">VOL +</span>
				</a>
				<a class="btn prev" href="/prev" data-action="/prev" aria-label="Previous Station">
					<span class="glyph">&#9664;</span>
					<span class="label">PREV</span>
				</a>
				<div class="hub" aria-hidden="true">
					<span>&#8767;</span>
					TUNER
				</div>
				<a class="btn next" href="/next" data-action="/next" aria-label="Next Station">
					<span class="glyph">&#9654;</span>
					<span class="label">NEXT</span>
				</a>
				<a class="btn vol-down" href="/vol_down" data-action="/vol_down" aria-label="Volume Down">
					<span class="glyph">&#9660;</span>
					<span class="label">VOL &minus;</span>
				</a>
			</nav>
		</div>

		<div class="power-row">
			<a id="power-btn" class="btn btn-power{{if not .Power}} ignition{{end}}" href="/power" data-action="/power" aria-label="Power">
				<span class="glyph">&#9211;</span>
				<span class="label" id="power-label">{{if .Power}}KILL SIGNAL{{else}}ENGAGE{{end}}</span>
			</a>
		</div>
	</main>

	<div id="pl-overlay" class="pl-overlay hidden" role="dialog" aria-modal="true" aria-label="Show Playlist">
		<div class="pl-panel">
			<div class="pl-head">
				<div>
					<div class="pl-title" id="pl-title">PLAYLIST</div>
					<div class="pl-show" id="pl-show"></div>
				</div>
				<div class="pl-actions">
					<button type="button" class="pl-icon-btn" id="pl-refresh" title="Refresh Playlist" aria-label="Refresh">&#8635;</button>
					<a class="pl-icon-btn hidden" id="pl-ext" href="#" target="_blank" rel="noopener" title="Open Source Playlist" aria-label="Open Source">&#8599;</a>
					<button type="button" class="pl-icon-btn" id="pl-close" title="Close" aria-label="Close">&times;</button>
				</div>
			</div>
			<div class="pl-list" id="pl-list"></div>
		</div>
	</div>

	<div id="arch-overlay" class="pl-overlay hidden" role="dialog" aria-modal="true" aria-label="Show Archives">
		<div class="pl-panel">
			<div class="pl-head">
				<div>
					<div class="pl-title" id="arch-title">ARCHIVES</div>
					<div class="pl-show">SELECT A RECORDED SHOW</div>
				</div>
				<div class="pl-actions">
					<button type="button" class="pl-icon-btn" id="arch-refresh" title="Refresh Archives" aria-label="Refresh">&#8635;</button>
					<button type="button" class="pl-icon-btn" id="arch-close" title="Close" aria-label="Close">&times;</button>
				</div>
			</div>
			<div class="pl-list" id="arch-list"></div>
		</div>
	</div>

	<div id="fx-overlay" class="pl-overlay hidden" role="dialog" aria-modal="true" aria-label="Decay FX Rack">
		<div class="pl-panel">
			<div class="pl-head">
				<div>
					<div class="pl-title">DECAY FX RACK</div>
					<div class="pl-show">STACK MULTIPLE CIRCUITS</div>
				</div>
				<div class="pl-actions">
					<button type="button" class="pl-icon-btn" id="fx-clear" title="Bypass All FX">BYPASS</button>
					<button type="button" class="pl-icon-btn" id="fx-close" title="Close" aria-label="Close">&times;</button>
				</div>
			</div>
			<div class="fx-grid" id="fx-grid">
				{{range .FXList}}
					<button type="button" class="pedal{{if .Enabled}} on{{end}}" data-fx-id="{{.ID}}">
						<span class="pedal-head">
							<span class="pedal-name">{{.Name}}</span>
							<span class="pedal-led"></span>
						</span>
						<span class="pedal-desc">{{.Desc}}</span>
					</button>
				{{end}}
			</div>
		</div>
	</div>

	<script>
	(function() {
		const remote = document.getElementById('remote');
		const screen = document.getElementById('screen');
		const led = document.getElementById('led');
		const ledText = document.getElementById('led-text');
		const onControls = document.getElementById('on-controls');
		const volMeter = document.getElementById('vol-meter');
		const volFill = document.getElementById('vol-fill');
		const volVal = document.getElementById('vol-val');
		const presets = document.getElementById('presets');
		const fxBtn = document.getElementById('fx-btn');
		const fxMode = document.getElementById('fx-mode');
		const fxOverlay = document.getElementById('fx-overlay');
		const fxGrid = document.getElementById('fx-grid');
		const fxClear = document.getElementById('fx-clear');
		const fxClose = document.getElementById('fx-close');
		const playlistBtn = document.getElementById('playlist-btn');
		const plOverlay = document.getElementById('pl-overlay');
		const plTitle = document.getElementById('pl-title');
		const plShow = document.getElementById('pl-show');
		const plList = document.getElementById('pl-list');
		const plExt = document.getElementById('pl-ext');
		const plRefresh = document.getElementById('pl-refresh');
		const plClose = document.getElementById('pl-close');
		const archiveBtn = document.getElementById('archive-btn');
		const archOverlay = document.getElementById('arch-overlay');
		const archTitle = document.getElementById('arch-title');
		const archList = document.getElementById('arch-list');
		const archRefresh = document.getElementById('arch-refresh');
		const archClose = document.getElementById('arch-close');
		const archBar = document.getElementById('arch-bar');
		const archTime = document.getElementById('arch-time');
		const archPause = document.getElementById('arch-pause');
		const liveBtn = document.getElementById('live-btn');
		const powerBtn = document.getElementById('power-btn');
		const powerLabel = document.getElementById('power-label');

		let inFlight = 0;
		let lastStation = (screen.querySelector('.station-name') || {}).textContent || '';
		let glitchTimer = null;
		const glitchChars = '█▓▒░/#%@01';

		function triggerSignalLock(targetEl, finalText) {
			if (glitchTimer) clearInterval(glitchTimer);
			screen.classList.add('glitching');
			let step = 0;
			const total = 8;
			glitchTimer = setInterval(function() {
				step++;
				if (step >= total) {
					clearInterval(glitchTimer);
					glitchTimer = null;
					targetEl.textContent = finalText;
					screen.classList.remove('glitching');
					return;
				}
				const locked = Math.floor((step / total) * finalText.length);
				let out = finalText.slice(0, locked);
				for (let i = locked; i < finalText.length; i++) {
					out += finalText[i] === ' ' ? ' ' : glitchChars[Math.floor(Math.random() * glitchChars.length)];
				}
				targetEl.textContent = out;
			}, 36);
		}

		function el(tag, cls, text) {
			const node = document.createElement(tag);
			if (cls) node.className = cls;
			if (text !== undefined) node.textContent = text;
			return node;
		}

		function fmtSec(sec) {
			sec = Math.max(0, Math.floor(sec || 0));
			const h = Math.floor(sec / 3600);
			const m = Math.floor((sec % 3600) / 60);
			const s = sec % 60;
			const pad = function(n) { return n < 10 ? '0' + n : '' + n; };
			return h > 0 ? h + ':' + pad(m) + ':' + pad(s) : pad(m) + ':' + pad(s);
		}

		function render(st) {
			const isArch = !!st.power && !!st.archive_title;
			led.classList.toggle('on', !!st.power && !st.archive_paused);
			ledText.textContent = !st.power ? 'DEAD' : (isArch ? (st.archive_paused ? 'PAUSED' : 'TAPE') : 'SIGNAL');
			onControls.classList.toggle('hidden', !st.power);
			archBar.classList.toggle('hidden', !isArch);
			powerBtn.classList.toggle('ignition', !st.power);
			powerLabel.textContent = st.power ? 'KILL SIGNAL' : 'ENGAGE';

			if (isArch) {
				archPause.textContent = st.archive_paused ? '\u25B6' : '\u275A\u275A';
				archTime.textContent = st.archive_dur > 0
					? fmtSec(st.archive_pos) + ' / ' + fmtSec(st.archive_dur)
					: fmtSec(st.archive_pos);
			}

			screen.textContent = '';
			if (st.power) {
				const name = st.name || '';
				const titleEl = el('div', 'station-name', name);
				screen.appendChild(titleEl);
				if (name && name !== lastStation) {
					triggerSignalLock(titleEl, name);
				}
				lastStation = name;
				const meta = st.status || {};
				if (meta.Show) screen.appendChild(el('div', 'meta', meta.Show));
				if (meta.Artist) screen.appendChild(el('div', 'meta', meta.Artist));
				if (meta.Track) screen.appendChild(el('div', 'meta sub', meta.Track));
				if (meta.Album) screen.appendChild(el('div', 'meta sub', meta.Album));
			} else {
				lastStation = '';
				const sb = el('div', 'standby', '// NO SIGNAL //');
				sb.appendChild(el('small', '', 'CARRIER DECAYED'));
				screen.appendChild(sb);
			}

			if (typeof st.volume === 'number' && st.volume >= 0) {
				volMeter.style.display = '';
				const v = Math.max(0, Math.min(100, st.volume));
				volFill.style.width = v + '%';
				volVal.textContent = v + '%';
			} else {
				volMeter.style.display = 'none';
			}

			if (st.fx) {
				fxMode.textContent = st.fx;
				fxBtn.classList.toggle('engaged', st.fx !== 'CLEAN');
			}

			if (Array.isArray(st.fx_list)) {
				fxGrid.textContent = '';
				st.fx_list.forEach(function(fx) {
					const btn = el('button', 'pedal' + (fx.enabled ? ' on' : ''));
					btn.type = 'button';
					btn.dataset.fxId = fx.id;
					const head = el('span', 'pedal-head');
					head.appendChild(el('span', 'pedal-name', fx.name));
					head.appendChild(el('span', 'pedal-led'));
					btn.appendChild(head);
					btn.appendChild(el('span', 'pedal-desc', fx.desc));
					fxGrid.appendChild(btn);
				});
			}

			const hasPl = !!st.has_playlist && !!st.power;
			playlistBtn.disabled = !hasPl;
			playlistBtn.setAttribute('aria-disabled', hasPl ? 'false' : 'true');
			if (!hasPl) {
				plOverlay.classList.add('hidden');
			}

			const hasArch = !!st.has_archive && !!st.power;
			archiveBtn.disabled = !hasArch;
			archiveBtn.setAttribute('aria-disabled', hasArch ? 'false' : 'true');
			archiveBtn.classList.toggle('engaged', isArch);
			if (!hasArch) {
				archOverlay.classList.add('hidden');
			}

			if (Array.isArray(st.stations)) {
				presets.textContent = '';
				st.stations.forEach(function(name, i) {
					const a = el('a', 'preset' + (i === st.station_idx ? ' active' : ''), name);
					a.href = '/station?i=' + i;
					a.dataset.action = '/station?i=' + i;
					presets.appendChild(a);
				});
			}
		}

		async function sendAction(url) {
			inFlight++;
			remote.classList.add('busy');
			try {
				const res = await fetch(url, {
					headers: { 'X-Requested-With': 'fetch', 'Accept': 'application/json' },
					cache: 'no-store'
				});
				if (res.ok) {
					render(await res.json());
				}
			} catch (e) {
				console.error(e);
			} finally {
				inFlight--;
				if (inFlight <= 0) {
					inFlight = 0;
					remote.classList.remove('busy');
				}
			}
		}

		remote.addEventListener('click', function(ev) {
			const link = ev.target.closest('a[data-action]');
			if (!link) return;
			ev.preventDefault();
			sendAction(link.dataset.action);
		});

		async function loadPlaylist() {
			plTitle.textContent = 'PLAYLIST // ' + (lastStation || '');
			plShow.textContent = '';
			plExt.classList.add('hidden');
			plList.textContent = '';
			plList.appendChild(el('div', 'pl-empty', '// SCANNING LOG... //'));
			try {
				const res = await fetch('/api/playlist', { cache: 'no-store' });
				const data = await res.json();
				plList.textContent = '';
				if (!res.ok) {
					plList.appendChild(el('div', 'pl-empty', '// ' + (data.error || 'UNAVAILABLE') + ' //'));
					return;
				}
				if (data.show) plShow.textContent = data.show;
				if (data.url) {
					plExt.href = data.url;
					plExt.classList.remove('hidden');
				}
				const entries = Array.isArray(data.entries) ? data.entries : [];
				if (entries.length === 0) {
					plList.appendChild(el('div', 'pl-empty', '// NO TRACKS LOGGED //'));
					return;
				}
				entries.forEach(function(item, idx) {
					const row = el('div', 'pl-item' + (idx === 0 ? ' now' : ''));
					const top = el('div', 'pl-row-top');
					top.appendChild(el('div', 'pl-artist', item.artist || item.track || ''));
					if (item.time) top.appendChild(el('div', 'pl-time', item.time));
					row.appendChild(top);
					if (item.artist && item.track) row.appendChild(el('div', 'pl-track', item.track));
					if (item.album) row.appendChild(el('div', 'pl-album', item.album));
					plList.appendChild(row);
				});
			} catch (e) {
				plList.textContent = '';
				plList.appendChild(el('div', 'pl-empty', '// SIGNAL LOST //'));
			}
		}

		playlistBtn.addEventListener('click', function() {
			if (playlistBtn.disabled) return;
			plOverlay.classList.remove('hidden');
			loadPlaylist();
		});

		plRefresh.addEventListener('click', loadPlaylist);
		plClose.addEventListener('click', function() {
			plOverlay.classList.add('hidden');
		});
		plOverlay.addEventListener('click', function(ev) {
			if (ev.target === plOverlay) plOverlay.classList.add('hidden');
		});

		async function postJSON(url, body) {
			inFlight++;
			remote.classList.add('busy');
			try {
				const res = await fetch(url, {
					method: 'POST',
					headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
					body: body ? JSON.stringify(body) : '{}',
					cache: 'no-store'
				});
				if (res.ok) {
					render(await res.json());
				}
			} catch (e) {
				console.error(e);
			} finally {
				inFlight--;
				if (inFlight <= 0) {
					inFlight = 0;
					remote.classList.remove('busy');
				}
			}
		}

		async function loadArchives() {
			archTitle.textContent = 'ARCHIVES // ' + (lastStation || '');
			archList.textContent = '';
			archList.appendChild(el('div', 'pl-empty', '// SCANNING TAPES... //'));
			try {
				const res = await fetch('/api/archives', { cache: 'no-store' });
				const shows = await res.json();
				archList.textContent = '';
				if (!res.ok || !Array.isArray(shows)) {
					archList.appendChild(el('div', 'pl-empty', '// UNAVAILABLE //'));
					return;
				}
				if (shows.length === 0) {
					archList.appendChild(el('div', 'pl-empty', '// NO ARCHIVES FOUND //'));
					return;
				}
				shows.forEach(function(show) {
					const btn = el('button', 'arch-item');
					btn.type = 'button';
					const top = el('div', 'pl-row-top');
					top.appendChild(el('div', 'pl-artist', show.title || 'Untitled'));
					if (show.date) top.appendChild(el('div', 'pl-time', show.date));
					btn.appendChild(top);
					const badges = el('div', 'arch-badges');
					if (show.stream_urls && show.stream_urls.length > 1) {
						badges.appendChild(el('span', 'arch-badge', show.stream_urls.length + 'H'));
					}
					if (show.playlist_url) {
						badges.appendChild(el('span', 'arch-badge', 'PLAYLIST'));
					}
					if (badges.childNodes.length > 0) btn.appendChild(badges);
					btn.addEventListener('click', function() {
						archOverlay.classList.add('hidden');
						postJSON('/api/archive/play', show);
					});
					archList.appendChild(btn);
				});
			} catch (e) {
				archList.textContent = '';
				archList.appendChild(el('div', 'pl-empty', '// SIGNAL LOST //'));
			}
		}

		archiveBtn.addEventListener('click', function() {
			if (archiveBtn.disabled) return;
			archOverlay.classList.remove('hidden');
			loadArchives();
		});
		archRefresh.addEventListener('click', loadArchives);
		archClose.addEventListener('click', function() {
			archOverlay.classList.add('hidden');
		});
		archOverlay.addEventListener('click', function(ev) {
			if (ev.target === archOverlay) archOverlay.classList.add('hidden');
		});

		liveBtn.addEventListener('click', function() {
			postJSON('/api/archive/live');
		});
		archPause.addEventListener('click', function() {
			postJSON('/api/archive/ctrl', { cmd: 'pause' });
		});
		archBar.addEventListener('click', function(ev) {
			const btn = ev.target.closest('button[data-arch-seek]');
			if (!btn) return;
			postJSON('/api/archive/ctrl', { cmd: 'seek', seconds: parseInt(btn.dataset.archSeek, 10) });
		});

		fxBtn.addEventListener('click', function() {
			fxOverlay.classList.remove('hidden');
		});
		fxClose.addEventListener('click', function() {
			fxOverlay.classList.add('hidden');
		});
		fxOverlay.addEventListener('click', function(ev) {
			if (ev.target === fxOverlay) fxOverlay.classList.add('hidden');
		});
		fxClear.addEventListener('click', function() {
			postJSON('/api/fx/clear');
		});
		fxGrid.addEventListener('click', function(ev) {
			const pedal = ev.target.closest('button[data-fx-id]');
			if (!pedal) return;
			postJSON('/api/fx/toggle', { id: pedal.dataset.fxId });
		});

		setInterval(async function() {
			if (inFlight > 0 || document.hidden) return;
			try {
				const res = await fetch('/api/status', { cache: 'no-store' });
				if (res.ok && inFlight === 0) {
					render(await res.json());
				}
			} catch (e) {}
		}, 2000);
	})();
	</script>
</body>
</html>
`
