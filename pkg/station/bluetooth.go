package station

import (
	"bytes"
	_ "embed"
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
	py := `from gi.repository import Gio
bus = Gio.bus_get_sync(Gio.BusType.SYSTEM, None)
res = bus.call_sync(
    "org.bluez", "/", "org.freedesktop.DBus.ObjectManager",
    "GetManagedObjects", None, None, Gio.DBusCallFlags.NONE, -1, None
)
for ifaces in res.unpack()[0].values():
    dev = ifaces.get("org.bluez.Device1")
    if dev and dev.get("Connected"):
        print(dev.get("Name") or dev.get("Alias") or "")
        break
`

	cmd := exec.Command("python3", "-c", py)
	out, err := cmd.Output()
	log.Printf("got bluetooth status %q %v", string(out), err)
	if err != nil {
		log.Printf("bluetooth status failed: %v", err)
		return Status{}
	}

	return Status{
		Show: strings.TrimSpace(string(out)),
	}
}
