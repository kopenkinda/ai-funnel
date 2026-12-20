package funnel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image/png"
	"io"
	"net/http"
	"testing"
)

func TestConnectionIconBitmapICOTransparencyAndBounds(t *testing.T) {
	const size = 128
	dib := make([]byte, 40+size*size*4+size/8*size)
	binary.LittleEndian.PutUint32(dib[:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], size)
	binary.LittleEndian.PutUint32(dib[8:12], size*2)
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	for pixel := 0; pixel < size*size; pixel++ {
		dib[40+pixel*4+2] = 200
	}
	// Transparent top-left pixel in the bottom-up AND mask.
	dib[40+size*size*4+(size-1)*size/8] = 0x80
	container := make([]byte, 22)
	binary.LittleEndian.PutUint16(container[2:4], 1)
	binary.LittleEndian.PutUint16(container[4:6], 1)
	binary.LittleEndian.PutUint32(container[14:18], uint32(len(dib)))
	binary.LittleEndian.PutUint32(container[18:22], 22)
	container = append(container, dib...)
	data, err := normalizeIcon(container)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, transparent := decoded.At(0, 0).RGBA()
	red, _, _, opaque := decoded.At(64, 64).RGBA()
	if transparent != 0 || opaque != 65535 || red == 0 {
		t.Fatal("ICO transparency or color lost")
	}
	for _, invalid := range [][]byte{dib[:50], append([]byte(nil), dib...)} {
		if len(invalid) > 50 {
			binary.LittleEndian.PutUint32(invalid[4:8], 0x7fffffff)
		}
		if _, err := normalizeICOBitmap(invalid); err == nil {
			t.Fatal("unbounded/truncated DIB accepted")
		}
	}
}

func TestGoogleFaviconMissingDomainDoesNotAcceptBody(t *testing.T) {
	// Actual s2 missing-domain response captured with sz=128. Google still
	// returns a small default globe; HTTP 404 must win over a valid PNG body.
	const encoded = "iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAYAAAAf8/9hAAAACXBIWXMAAAsSAAALEgHS3X78AAACiElEQVQ4EaVTzU8TURCf2tJuS7tQtlRb6UKBIkQwkRRSEzkQgyEc6lkOKgcOph78Y+CgjXjDs2i44FXY9AMTlQRUELZapVlouy3d7kKtb0Zr0MSLTvL2zb75eL838xtTvV6H/xELBptMJojeXLCXyobnyog4YhzXYvmCFi6qVSfaeRdXdrfaU1areV5KykmX06rcvzumjY/1ggkR3Jh+bNf1mr8v1D5bLuvR3qDgFbvbBJYIrE1mCIoCrKxsHuzK+Rzvsi29+6DEbTZz9unijEYI8ObBgXOzlcrx9OAlXyDYKUCzwwrDQx1wVDGg089Dt+gR3mxmhcUnaWeoxwMbm/vzDFzmDEKMMNhquRqduT1KwXiGt0vre6iSeAUHNDE0d26NBtAXY9BACQyjFusKuL2Ry+IPb/Y9ZglwuVscdHaknUChqLF/O4jn3V5dP4mhgRJgwSYm+gV0Oi3XrvYB30yvhGa7BS70eGFHPoTJyQHhMK+F0ZesRVVznvXw5Ixv7/C10moEo6OZXbWvlFAF9FVZDOqEABUMRIkMd8GnLwVWg9/RkJF9sA4oDfYQAuzzjqzwvnaRUFxn/X2ZlmGLXAE7AL52B4xHgqAUqrC1nSNuoJkQtLkdqReszz/9aRvq90NOKdOS1nch8TpL555WDp49f3uAMXhACRjD5j4ykuCtf5PP7Fm1b0DIsl/VHGezzP1KwOiZQobFF9YyjSRYQETRENSlVzI8iK9mWlzckpSSCQHVALmN9Az1euDho9Xo8vKGd2rqooA8yBcrwHgCqYR0kMkWci08t/R+W4ljDCanWTg9TJGwGNaNk3vYZ7VUdeKsYJGFNkfSzjXNrSX20s4/h6kB81/271ghG17l+rPTAAAAAElFTkSuQmCC"
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !googleIconPlaceholder(data) {
		t.Fatal("known default globe not recognized")
	}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	if _, err := fetchIconResource(context.Background(), client, "https://www.google.com/s2/favicons?sz=128&alt=404&domain=missing.invalid"); err == nil {
		t.Fatal("404 PNG placeholder accepted")
	}
	if _, err := normalizeIcon(data); err == nil {
		t.Fatal("undersized default globe accepted")
	}
}
