package web

import (
	"html/template"
	"log"
	"net/http"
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

type Status struct {
	Power  bool
	Name   string
	Status station.Status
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

func (w *Web) ListenAndUpdate(eventCh chan<- events.Event, statusCh <-chan Status) error {
	t, err := template.New("FreqM0d").Parse(tpl)
	if err != nil {
		return err
	}
	http.HandleFunc("/", func(res http.ResponseWriter, _ *http.Request) {
		log.Printf("serving /")
		w.stMu.RLock()
		st := w.status
		defer w.stMu.RUnlock()
		if err := t.Execute(res, st); err != nil {
			log.Printf("Template failed: %v", err)
		}
	})
	for str, ev := range evMap {
		sstr := str
		sev := ev
		http.HandleFunc("/"+str, func(res http.ResponseWriter, req *http.Request) {
			w.mu.Lock()
			defer w.mu.Unlock()
			log.Printf("serving /%s", sstr)
			eventCh <- sev
			// Wait for return event.
			st := <-statusCh
			w.stMu.Lock()
			w.status = st
			w.stMu.Unlock()
			http.Redirect(res, req, "/", 307)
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
	<meta http-equiv="refresh" content="10">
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
			padding: max(14px, env(safe-area-inset-top)) 14px max(14px, env(safe-area-inset-bottom));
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
			padding: 18px 16px 20px;
			backdrop-filter: blur(1px);
			-webkit-backdrop-filter: blur(1px);
			display: flex;
			flex-direction: column;
			gap: 16px;
		}

		.header {
			display: flex;
			align-items: center;
			justify-content: space-between;
			border-bottom: 1px dashed rgba(255, 36, 56, 0.28);
			padding-bottom: 10px;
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
			padding: 16px 14px;
			min-height: 122px;
			display: flex;
			flex-direction: column;
			justify-content: center;
			gap: 5px;
			box-shadow:
				inset 0 0 22px rgba(0, 0, 0, 0.95),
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
			font-size: 1.65rem;
			font-weight: 800;
			letter-spacing: 0.08em;
			text-transform: uppercase;
			color: var(--sig);
			text-shadow:
				0 0 10px rgba(255, 36, 56, 0.6),
				-1.5px 0 rgba(255, 36, 56, 0.7),
				1.5px 0 rgba(0, 240, 220, 0.25);
			line-height: 1.15;
			word-break: break-word;
		}

		.meta {
			font-size: 0.92rem;
			color: var(--ash);
			opacity: 0.9;
			line-height: 1.3;
			word-break: break-word;
			text-shadow: 0 0 6px rgba(255, 36, 56, 0.22);
		}

		.meta.sub {
			font-size: 0.82rem;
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
				0 5px 0 #050304,
				0 8px 16px rgba(0, 0, 0, 0.75),
				inset 0 1px 0 rgba(255, 160, 150, 0.12),
				inset 0 -2px 6px rgba(0, 0, 0, 0.85);
			min-height: 74px;
			user-select: none;
			-webkit-user-select: none;
			transition: transform 60ms ease, box-shadow 80ms ease, border-color 80ms ease, color 80ms ease;
			overflow: hidden;
		}

		/* Decayed noise scratch on every keycap */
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
			font-size: 1.45rem;
			line-height: 1;
			color: var(--sig);
			text-shadow:
				0 0 8px rgba(255, 36, 56, 0.45),
				-1px 0 rgba(255, 36, 56, 0.65),
				1px 0 rgba(0, 240, 220, 0.25);
		}

		.btn .label {
			font-size: 0.72rem;
			font-weight: 700;
			letter-spacing: 0.18em;
			text-transform: uppercase;
			color: var(--ash);
		}

		.btn:hover {
			border-color: rgba(255, 48, 66, 0.8);
			color: #fff;
		}

		/* Feedback overdrive on press */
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
			grid-template-rows: repeat(3, 76px);
			gap: 10px;
			padding: 4px 0;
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
			padding-top: 6px;
			border-top: 1px dashed rgba(255, 36, 56, 0.25);
		}

		.btn-power {
			width: 100%;
			min-height: 60px;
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
			min-height: 86px;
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

		@keyframes flicker {
			0%, 19%, 21%, 63%, 65%, 100% { opacity: 1; }
			20%, 64% { opacity: 0.45; }
		}
	</style>
</head>
<body>
	<main class="remote">
		<header class="header">
			<div class="brand">FREQ//M0D</div>
			<div class="led-wrap">
				<span>{{if .Power}}SIGNAL{{else}}DEAD{{end}}</span>
				<span class="led{{if .Power}} on{{end}}"></span>
			</div>
		</header>

		<section class="screen">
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

		{{if .Power}}
			<nav class="dpad" aria-label="Radio Controls">
				<a class="btn vol-up" href="/vol_up" aria-label="Volume Up">
					<span class="glyph">&#9650;</span>
					<span class="label">VOL +</span>
				</a>
				<a class="btn prev" href="/prev" aria-label="Previous Station">
					<span class="glyph">&#9664;</span>
					<span class="label">PREV</span>
				</a>
				<div class="hub" aria-hidden="true">
					<span>&#8767;</span>
					TUNER
				</div>
				<a class="btn next" href="/next" aria-label="Next Station">
					<span class="glyph">&#9654;</span>
					<span class="label">NEXT</span>
				</a>
				<a class="btn vol-down" href="/vol_down" aria-label="Volume Down">
					<span class="glyph">&#9660;</span>
					<span class="label">VOL &minus;</span>
				</a>
			</nav>
			<div class="power-row">
				<a class="btn btn-power" href="/power" aria-label="Power Off">
					<span class="glyph">&#9211;</span>
					<span class="label">KILL SIGNAL</span>
				</a>
			</div>
		{{else}}
			<div class="power-row">
				<a class="btn btn-power ignition" href="/power" aria-label="Power On">
					<span class="glyph">&#9211;</span>
					<span class="label">ENGAGE</span>
				</a>
			</div>
		{{end}}
	</main>
</body>
</html>
`
