package app

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"mime"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/disintegration/imaging"
	"github.com/razzie-cloud/files/internal/storage"
	"github.com/razzie-cloud/files/internal/store"
	"golang.org/x/image/draw"
)

const maxCastPhotoBytes = 64 << 20

func (s *Server) serveCastPhoto(w http.ResponseWriter, r *http.Request, fs storage.FS, key string) {
	data, err := s.castPhoto(r.Context(), fs, key)
	if err != nil {
		playbackError(w, err)
		return
	}
	// Keep the same single-range policy as ordinary downloads. Offsets and
	// Content-Length refer to the prepared picture, including on sender HEAD.
	size := int64(len(data))
	if _, _, _, err := parseRange(r.Header.Get("Range"), size); err != nil {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	w.Header().Set("Content-Type", castType(key))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": path.Base(key)}))
	http.ServeContent(w, r, key, time.Time{}, bytes.NewReader(data))
}

func (s *Server) castPhoto(ctx context.Context, fs storage.FS, key string) ([]byte, error) {
	// Bound peak memory across concurrent public requests, including orientation
	// transforms. Release the slot before streaming to a slow receiver.
	select {
	case s.photoSlot <- struct{}{}:
		defer func() { <-s.photoSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	info, err := fs.Stat(ctx, key)
	if err != nil {
		return nil, err
	}
	if info.Directory || info.Size < 12 {
		return nil, errCastMedia
	}
	if info.Size > maxCastPhotoBytes {
		return nil, storage.ErrTooLarge
	}
	in, err := fs.Open(ctx, key, 0, info.Size-1)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	if in.Size != info.Size {
		return nil, store.ErrConflict
	}
	// Validate and decode the same snapshot. JPEG metadata before the frame
	// header can span many segments, well beyond the MP4 probe size.
	data := make([]byte, info.Size)
	if _, err := io.ReadFull(in, data); err != nil {
		return nil, err
	}
	isJPEG := castType(key) == "image/jpeg"
	config := png.DecodeConfig
	maxPixels := int64(24_000_000) // 16-bit RGBA PNG can require eight bytes per pixel.
	if isJPEG {
		config = jpeg.DecodeConfig
		maxPixels = 52_000_000
	}
	cfg, err := config(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return nil, errCastMedia
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels || cfg.Width > 32768 || cfg.Height > 32768 {
		return nil, storage.ErrTooLarge
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	src, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(isJPEG))
	if err != nil {
		return nil, errCastMedia
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bounds := src.Bounds()
	scale := min(1280/float64(bounds.Dx()), 720/float64(bounds.Dy()))
	if scale < 1 {
		width := max(1, int(math.Round(float64(bounds.Dx())*scale)))
		height := max(1, int(math.Round(float64(bounds.Dy())*scale)))
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, bounds, draw.Src, nil)
		src = dst
	}
	var out bytes.Buffer
	if isJPEG {
		err = jpeg.Encode(&out, src, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&out, src)
	}
	return out.Bytes(), err
}
