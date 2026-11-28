package e2e

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func decodePNGFile(t *testing.T, path string) image.Image {
	t.Helper()
	data, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		t.Fatalf("read PNG %q: %v", path, err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode PNG %q: %v", path, err)
	}
	return img
}

func hasRedPixel(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			if r > g+0x3000 && r > bl+0x3000 {
				return true
			}
		}
	}
	return false
}

func TestReadImageColorOnTmux(t *testing.T) {
	r := newRig(t)
	colored := tmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "colorpane", "--",
		"sh", "-c", `printf '\033[31mRED_TEXT\033[0m plain\n'; sleep 60`)
	tmux(t, "set-option", "-p", "-t", colored, "@termctl_label", "colorpane")
	waitFor(t, "RED_TEXT on tmux", func() bool {
		return strings.Contains(tmux(t, "capture-pane", "-p", "-t", colored), "RED_TEXT")
	})

	code, out, stderr := r.ops(r.sender, "read", "colorpane", "--image")
	if code != 0 {
		t.Fatalf("read --image: exit %d %q %q", code, out, stderr)
	}
	img := decodePNGFile(t, out)
	if !hasRedPixel(img) {
		t.Fatalf("tmux read --image produced no red pixel (%T %v)", img, img.Bounds())
	}

	code, out, stderr = r.ops(r.sender, "read", "colorpane", "--image", "--gray")
	if code != 0 {
		t.Fatalf("read --image --gray: exit %d %q %q", code, out, stderr)
	}
	grayImg := decodePNGFile(t, out)
	if _, ok := grayImg.(*image.Gray); !ok {
		t.Fatalf("tmux read --image --gray returned %T, want *image.Gray", grayImg)
	}
}

func TestRexReadImageColor(t *testing.T) {
	r := newRexRig(t)
	script := filepath.Join(r.dir, "color.sh")
	if err := os.WriteFile(script, []byte("printf '\\033[31mRED_TEXT\\033[0m plain\\n'\nsleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	id := r.native(r.ok("termctl", "spawn", "--where", "split", "--title", "colorpane", "sh", script))
	defer r.run("termctl", "close", "rex:"+id)
	waitFor(t, "RED_TEXT on Rex", func() bool {
		code, out, _ := r.run("harness-ops", "read", "rex:"+id)
		return code == 0 && strings.Contains(out, "RED_TEXT")
	})

	out := r.ok("harness-ops", "read", "rex:"+id, "--image")
	img := decodePNGFile(t, out)
	if !hasRedPixel(img) {
		t.Fatalf("Rex read --image produced no red pixel (%T %v)", img, img.Bounds())
	}

	out = r.ok("harness-ops", "read", "rex:"+id, "--image", "--gray")
	grayImg := decodePNGFile(t, out)
	if _, ok := grayImg.(*image.Gray); !ok {
		t.Fatalf("Rex read --image --gray returned %T, want *image.Gray", grayImg)
	}
}
