package espflash

import "testing"

func TestLoadEmbeddedBundleAndAppImage(t *testing.T) {
	bundle, meta, err := LoadEmbeddedBundle()
	if err != nil {
		t.Fatalf("LoadEmbeddedBundle: %v", err)
	}
	if meta.Transport != "universal" || meta.Version == "" {
		t.Fatalf("unexpected embedded manifest: %+v", meta)
	}
	if bundle.Chip != "esp32s3" || len(bundle.Segments) < 4 {
		t.Fatalf("unexpected embedded bundle: chip=%q segments=%d", bundle.Chip, len(bundle.Segments))
	}
	wantOffsets := map[uint32]bool{0x0: false, 0x8000: false, 0xf000: false, 0x20000: false}
	for _, seg := range bundle.Segments {
		if len(seg.Data) == 0 {
			t.Fatalf("empty embedded segment %s", seg.Name)
		}
		if _, ok := wantOffsets[seg.Offset]; ok {
			wantOffsets[seg.Offset] = true
		}
	}
	for off, seen := range wantOffsets {
		if !seen {
			t.Fatalf("missing expected flash offset 0x%X", off)
		}
	}

	app, appMeta, err := LoadEmbeddedAppImage()
	if err != nil {
		t.Fatalf("LoadEmbeddedAppImage: %v", err)
	}
	if appMeta.Version != meta.Version || len(app) < 100000 {
		t.Fatalf("unexpected embedded app image: len=%d version=%q", len(app), appMeta.Version)
	}
}
