package runtime

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
)

// Mirrors Pi packages/coding-agent/src/utils/mime.ts: magic-byte detection for
// model-supported image formats (JPEG excluding JPEG-LS, non-animated PNG,
// GIF87a/89a, WebP, and valid DIB BMP).

const imageTypeSniffBytes = 4100

var pngSignature = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

// DetectSupportedImageMimeType sniffs image magic bytes from buffer and returns
// the canonical MIME type, or "" if unsupported/not an image.
func DetectSupportedImageMimeType(buf []byte) string {
	if len(buf) >= 4 && buf[0] == 0xff && buf[1] == 0xd8 && buf[2] == 0xff {
		if buf[3] == 0xf7 { // JPEG-LS
			return ""
		}
		return "image/jpeg"
	}
	if len(buf) >= len(pngSignature) && bytes.Equal(buf[:len(pngSignature)], pngSignature) {
		if isValidPNG(buf) && !isAnimatedPNG(buf) {
			return "image/png"
		}
		return ""
	}
	if len(buf) >= 6 && (string(buf[:6]) == "GIF87a" || string(buf[:6]) == "GIF89a") {
		return "image/gif"
	}
	if len(buf) >= 12 && string(buf[:4]) == "RIFF" && string(buf[8:12]) == "WEBP" {
		return "image/webp"
	}
	if len(buf) >= 2 && buf[0] == 'B' && buf[1] == 'M' && isValidBMP(buf) {
		return "image/bmp"
	}
	return ""
}

// DetectSupportedImageMimeTypeFromFile reads up to 4100 leading bytes from path
// and detects supported image MIME types.
func DetectSupportedImageMimeTypeFromFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, imageTypeSniffBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	return DetectSupportedImageMimeType(buf[:n]), nil
}

func isValidPNG(buf []byte) bool {
	if len(buf) < 16 {
		return false
	}
	ihdrLen := binary.BigEndian.Uint32(buf[len(pngSignature) : len(pngSignature)+4])
	return ihdrLen == 13 && string(buf[12:16]) == "IHDR"
}

func isAnimatedPNG(buf []byte) bool {
	offset := len(pngSignature)
	for offset+8 <= len(buf) {
		chunkLen := int(binary.BigEndian.Uint32(buf[offset : offset+4]))
		chunkType := string(buf[offset+4 : offset+8])
		if chunkType == "acTL" {
			return true
		}
		if chunkType == "IDAT" {
			return false
		}
		next := offset + 8 + chunkLen + 4
		if next <= offset || next > len(buf) {
			return false
		}
		offset = next
	}
	return false
}

func isValidBMP(buf []byte) bool {
	if len(buf) < 26 {
		return false
	}
	declaredFileSize := binary.LittleEndian.Uint32(buf[2:6])
	pixelDataOffset := binary.LittleEndian.Uint32(buf[10:14])
	dibHeaderSize := binary.LittleEndian.Uint32(buf[14:18])
	if declaredFileSize != 0 && declaredFileSize < 26 {
		return false
	}
	if pixelDataOffset < 14+dibHeaderSize {
		return false
	}
	if declaredFileSize != 0 && pixelDataOffset >= declaredFileSize {
		return false
	}
	var colorPlanes, bitsPerPixel uint16
	switch {
	case dibHeaderSize == 12:
		colorPlanes = binary.LittleEndian.Uint16(buf[22:24])
		bitsPerPixel = binary.LittleEndian.Uint16(buf[24:26])
	case dibHeaderSize >= 40 && dibHeaderSize <= 124:
		if len(buf) < 30 {
			return false
		}
		colorPlanes = binary.LittleEndian.Uint16(buf[26:28])
		bitsPerPixel = binary.LittleEndian.Uint16(buf[28:30])
	default:
		return false
	}
	if colorPlanes != 1 {
		return false
	}
	switch bitsPerPixel {
	case 1, 4, 8, 16, 24, 32:
		return true
	default:
		return false
	}
}
