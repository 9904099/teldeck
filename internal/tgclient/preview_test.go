package tgclient

import (
	"io"
	"testing"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/gotd/td/tg"
)

func TestChooseThumbnailPrefersSmallestUsablePreviewAtLeast320Pixels(t *testing.T) {
	typeName, size, cached, ok := chooseThumbnail([]tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "s", W: 90, H: 90, Size: 100},
		&tg.PhotoSize{Type: "x", W: 1280, H: 720, Size: 9000},
		&tg.PhotoSize{Type: "m", W: 320, H: 180, Size: 1200},
		&tg.PhotoSize{Type: "l", W: 640, H: 360, Size: 3600},
	})
	if !ok || typeName != "m" || size != 1200 || cached != nil {
		t.Fatalf("thumbnail type=%q size=%d cached=%x ok=%v", typeName, size, cached, ok)
	}
}

func TestChooseThumbnailFallsBackToLargestSmallPreview(t *testing.T) {
	want := []byte("cached thumbnail")
	typeName, size, cached, ok := chooseThumbnail([]tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "s", W: 90, H: 90, Size: 100},
		&tg.PhotoCachedSize{Type: "m", W: 240, H: 135, Bytes: want},
	})
	if !ok || typeName != "m" || size != int64(len(want)) || string(cached) != string(want) {
		t.Fatalf("thumbnail type=%q size=%d cached=%q ok=%v", typeName, size, cached, ok)
	}
}

func TestTelegramSourceReadsCachedThumbnailBytes(t *testing.T) {
	want := []byte("cached thumbnail")
	source := &telegramSource{media: catalog.Media{Size: int64(len(want))}, inline: want}
	got, err := io.ReadAll(io.NewSectionReader(source, 0, source.Size()))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("thumbnail=%q want=%q", got, want)
	}
}

func TestTelegramReadWindowAlignsArbitraryHTTPRanges(t *testing.T) {
	tests := []struct {
		name                  string
		offset                int64
		length                int
		wantOffset            int64
		wantLimit, wantPrefix int
	}{
		{name: "tiny unaligned range", offset: 2, length: 4, wantOffset: 0, wantLimit: 1024, wantPrefix: 2},
		{name: "crosses alignment boundary", offset: 1500, length: 700, wantOffset: 1024, wantLimit: 2048, wantPrefix: 476},
		{name: "caps one request at Telegram maximum", offset: 500, length: 2 << 20, wantOffset: 0, wantLimit: 1 << 20, wantPrefix: 500},
		{name: "never crosses a 1 MiB window", offset: 512 << 10, length: 1 << 20, wantOffset: 512 << 10, wantLimit: 512 << 10, wantPrefix: 0},
		{name: "aligned full window", offset: 3 << 20, length: 1 << 20, wantOffset: 3 << 20, wantLimit: 1 << 20, wantPrefix: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			offset, limit, prefix := telegramReadWindow(test.offset, test.length)
			if offset != test.wantOffset || limit != test.wantLimit || prefix != test.wantPrefix {
				t.Fatalf("window=(%d,%d,%d) want=(%d,%d,%d)", offset, limit, prefix, test.wantOffset, test.wantLimit, test.wantPrefix)
			}
			if offset%1024 != 0 || limit%1024 != 0 || limit > 1<<20 || offset/(1<<20) != (offset+int64(limit)-1)/(1<<20) {
				t.Fatalf("invalid Telegram precise window offset=%d limit=%d", offset, limit)
			}
		})
	}
}
