// 「[Fable 5.2] Package exiftest makes assets that carry EXIF, for tests.」
package exiftest

import "encoding/binary"

// 「[Fable 5.2] Describing is jpeg with one EXIF tag written into it: ImageDescription, as」
// 「[Fable 5.2] description. A phone writes a screenshot's as "Screenshot".」
func Describing(jpeg []byte, description string) []byte {
	text := append([]byte(description), 0)
	// 「[Fable 5.2] A TIFF block, big-endian: its header, one directory of one entry, and the text the entry points at.」
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1}
	tiff = append(tiff, 0x01, 0x0E, 0, 2) // ImageDescription, ASCII
	tiff = binary.BigEndian.AppendUint32(tiff, uint32(len(text)))
	tiff = binary.BigEndian.AppendUint32(tiff, 26) // where the text starts in the block
	tiff = append(tiff, 0, 0, 0, 0)                // no directory after this one
	tiff = append(tiff, text...)
	// 「[Fable 5.2] The APP1 segment that carries it, placed right after the JPEG's first marker.」
	segment := []byte{0xFF, 0xE1}
	segment = binary.BigEndian.AppendUint16(segment, uint16(2+6+len(tiff)))
	segment = append(segment, 'E', 'x', 'i', 'f', 0, 0)
	segment = append(segment, tiff...)
	out := append([]byte{}, jpeg[:2]...)
	out = append(out, segment...)
	return append(out, jpeg[2:]...)
}
