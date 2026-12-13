package station

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"image"
	_ "image/gif"
	"log"
	"os/exec"
	"strings"
)

//go:embed images/bluetooth.gif
var bluetoothLogoBytes []byte

type Bluetooth struct {
	logo image.Image
}

var _ Station = (*Bluetooth)(nil)

func NewBluetooth() *Bluetooth {
	logo, _, err := image.Decode(bytes.NewReader(bluetoothLogoBytes))
	if err != nil {
		log.Fatalf("Could not decode Bluetooth logo: %w", err)
	}

	return &Bluetooth{
		logo: logo,
	}
}

func (bt *Bluetooth) Name() string {
	return "Bluetooth"
}

func (bt *Bluetooth) Logo() image.Image {
	return bt.logo
}

func (bt *Bluetooth) StreamCmd() *exec.Cmd {
	return exec.Command("bluealsa-aplay")
}

func (bt *Bluetooth) Status() Status {
	py := `import json
from gi.repository import Gio

bus = Gio.bus_get_sync(Gio.BusType.SYSTEM, None)
res = bus.call_sync(
    "org.bluez", "/", "org.freedesktop.DBus.ObjectManager",
    "GetManagedObjects", None, None, Gio.DBusCallFlags.NONE, -1, None
)
objs = res.unpack()[0]

dev_path = None
out = {"Show": "", "Artist": "", "Track": "", "Album": ""}

for path, ifaces in objs.items():
    dev = ifaces.get("org.bluez.Device1")
    if dev and dev.get("Connected"):
        dev_path = path
        out["Show"] = dev.get("Name") or dev.get("Alias") or ""
        break

if dev_path:
    for path, ifaces in objs.items():
        player = ifaces.get("org.bluez.MediaPlayer1")
        if player and (path.startswith(dev_path + "/") or player.get("Device") == dev_path):
            track = player.get("Track") or {}
            out["Artist"] = str(track.get("Artist") or "")
            out["Track"] = str(track.get("Title") or "")
            out["Album"] = str(track.get("Album") or "")
            break

print(json.dumps(out))
`

	cmd := exec.Command("python3", "-c", py)
	out, err := cmd.Output()
	log.Printf("got bluetooth status %q %v", string(out), err)
	if err != nil {
		log.Printf("bluetooth status failed: %v", err)
		return Status{}
	}

	var s Status
	if err := json.Unmarshal(out, &s); err != nil {
		log.Printf("bluetooth status json failed: %v", err)
		return Status{}
	}

	s.Show = strings.TrimSpace(s.Show)
	s.Artist = strings.TrimSpace(s.Artist)
	s.Track = strings.TrimSpace(s.Track)
	s.Album = strings.TrimSpace(s.Album)
	return s
}
