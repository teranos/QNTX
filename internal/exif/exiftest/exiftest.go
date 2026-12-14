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
	return carrying(jpeg, tiff)
}

// 「[Fable 5.2] Photographed is jpeg with the EXIF a phone's camera writes into a photograph: SceneType,」
// 「[Fable 5.2] directly photographed, and Apple's maker note saying its ImageCaptureType.」
func Photographed(jpeg []byte, captureType uint32) []byte {
	be := binary.BigEndian
	// 「[Fable 5.2] Apple's note: its name, a version, the byte order, then a directory of one entry.」
	note := []byte("Apple iOS\x00\x00\x01MM")
	note = append(note, 0, 1)
	note = append(note, 0x00, 0x14, 0, 9) // ImageCaptureType, a signed long
	note = be.AppendUint32(note, 1)
	note = be.AppendUint32(note, captureType)
	note = append(note, 0, 0, 0, 0)
	// 「[Fable 5.2] The first directory points at the Exif one, at byte 26; the note follows that, at byte 56.」
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1}
	tiff = append(tiff, 0x87, 0x69, 0, 4) // the Exif directory, a long
	tiff = be.AppendUint32(tiff, 1)
	tiff = be.AppendUint32(tiff, 26)
	tiff = append(tiff, 0, 0, 0, 0)
	tiff = append(tiff, 0, 2)
	tiff = append(tiff, 0x92, 0x7C, 0, 7) // MakerNote, undefined bytes
	tiff = be.AppendUint32(tiff, uint32(len(note)))
	tiff = be.AppendUint32(tiff, 56)
	tiff = append(tiff, 0xA3, 0x01, 0, 7) // SceneType, one undefined byte
	tiff = be.AppendUint32(tiff, 1)
	tiff = append(tiff, 1, 0, 0, 0)
	tiff = append(tiff, 0, 0, 0, 0)
	tiff = append(tiff, note...)
	return carrying(jpeg, tiff)
}

// 「[Fable 5.2] carrying is jpeg with tiff in an APP1 segment, placed right after the JPEG's first marker.」
func carrying(jpeg, tiff []byte) []byte {
	segment := []byte{0xFF, 0xE1}
	segment = binary.BigEndian.AppendUint16(segment, uint16(2+6+len(tiff)))
	segment = append(segment, 'E', 'x', 'i', 'f', 0, 0)
	segment = append(segment, tiff...)
	out := append([]byte{}, jpeg[:2]...)
	out = append(out, segment...)
	return append(out, jpeg[2:]...)
}
