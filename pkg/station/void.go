package station

import (
	"image"
	"image/color"
	"math"
	"math/rand"
	"os/exec"
)

type Void struct {
	logo image.Image
}

var _ Station = (*Void)(nil)

func NewVoid() *Void {
	// Generate a procedural 64x64 glitchy concentric signal-void emblem.
	const w, h = 64, 64
	img := image.NewGray(image.Rect(0, 0, w, h))
	cx, cy := float64(w)/2, float64(h)/2
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			r := math.Hypot(dx, dy)
			// Concentric broken signal rings + scattered static speckles.
			if (math.Abs(r-26) < 1.3 || math.Abs(r-17) < 1.2 || math.Abs(r-8) < 1.1) && (x+y)%5 != 0 {
				img.SetGray(x, y, color.Gray{Y: 255})
			} else if r < 28 && rand.Intn(19) == 0 {
				img.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	return &Void{logo: img}
}

func (v *Void) Name() string {
	return "VOID"
}

func (v *Void) Logo() image.Image {
	return v.logo
}

func (v *Void) StreamCmd() *exec.Cmd {
	// Local generative dark ambient brown-noise + slowly beating sub-harmonic drone.
	graph := "av://lavfi:" +
		"anoisesrc=c=brown:r=44100:a=0.22,lowpass=f=280[n];" +
		"aevalsrc=(0.06+0.02*sin(2*PI*0.07*t))*sin(2*PI*55*t)" +
		"+(0.04+0.02*sin(2*PI*0.11*t))*sin(2*PI*55.35*t)" +
		"+0.03*sin(2*PI*82.4*t)" +
		"+(0.025+0.015*sin(2*PI*0.05*t))*sin(2*PI*110.15*t):s=44100[d];" +
		"[n][d]amix=inputs=2"
	return exec.Command("mpv", "--no-video", graph)
}

func (v *Void) Status() Status {
	return Status{
		Show:   "0.00 MHz // DEAD AIR",
		Artist: "BROWN NOISE + 55Hz DRONE",
		Track:  "LOCAL GENERATOR",
	}
}
