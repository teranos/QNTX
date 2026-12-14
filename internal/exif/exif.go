// 「[Fable 5.2] Package exif reads the EXIF an asset carries.」
package exif

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"

	errors "github.com/teranos/sacred-error"
)

// "know everythign that is possible to know about it, and then based on that data, decide what else we want to do,"
// "but its simpe exif in this case, why hide the technology"

// 「[Fable 5.2] Of is every EXIF tag content carries, by where it stands: "IFD/Model" is」
// "iPhone 14 Pro". An asset without EXIF has none, and that is no error.
func Of(content []byte) (map[string]string, error) {
	tags := map[string]string{}
	tiff, found := tiffOf(content)
	if !found {
		return tags, nil
	}
	var order binary.ByteOrder = binary.LittleEndian
	if tiff[0] == 'M' {
		order = binary.BigEndian
	}
	first := order.Uint32(tiff[4:8])
	if err := (reading{tiff: tiff, order: order, tags: tags}).directory("IFD", first, 0); err != nil {
		return tags, errors.Wrap(err, "the EXIF did not read")
	}
	return tags, nil
}

// 「[Fable 5.2] Names is where each tag stands, sorted: one order to show them in.」
func Names(tags map[string]string) []string {
	names := make([]string, 0, len(tags))
	for name := range tags {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// 「[Fable 5.2] EXIF is a TIFF: a header that says its byte order, then directories of tags.」
var (
	tiffLittle = []byte("II*\x00")
	tiffBig    = []byte("MM\x00*")
	// 「[Fable 5.2] A JPEG and a HEIC say "Exif" and two zero bytes before the TIFF; a PNG keeps it」
	// 「[Fable 5.2] in a chunk named eXIf.」
	inJPEG = []byte("Exif\x00\x00")
	inPNG  = []byte("eXIf")
)

func startsTIFF(at []byte) bool {
	return len(at) >= 8 && (bytes.HasPrefix(at, tiffLittle) || bytes.HasPrefix(at, tiffBig))
}

// 「[Fable 5.2] tiffOf is the TIFF that holds the EXIF of content, where content carries one: the」
// 「[Fable 5.2] file itself when it is a TIFF, as a DNG is, or what follows the mark a JPEG, a HEIC」
// 「[Fable 5.2] or a PNG puts before it.」
func tiffOf(content []byte) ([]byte, bool) {
	if startsTIFF(content) {
		return content, true
	}
	for _, mark := range [][]byte{inJPEG, inPNG} {
		rest := content
		for {
			at := bytes.Index(rest, mark)
			if at < 0 {
				break
			}
			rest = rest[at+len(mark):]
			if startsTIFF(rest) {
				return rest, true
			}
		}
	}
	return nil, false
}

// 「[Fable 5.2] The directories a tag points at, by the name each is known by.」
var children = map[string]map[uint16]string{
	"IFD":      {0x8769: "Exif", 0x8825: "GPSInfo"},
	"IFD/Exif": {0xA005: "Iop"},
}

// 「[Fable 5.2] deepest is how far one directory may point into another: a file that points in a」
// 「[Fable 5.2] circle is not followed round it.」
const deepest = 4

type reading struct {
	tiff  []byte
	order binary.ByteOrder
	tags  map[string]string
}

// 「[Fable 5.2] The size in bytes of one value of each TIFF type, 1 to 12.」
var sizes = [13]uint32{0, 1, 1, 2, 4, 8, 1, 1, 2, 4, 8, 4, 8}

// 「[Fable 5.2] directory reads the tags of the directory at offset into tags, under path, and the」
// 「[Fable 5.2] directories it points at.」
func (r reading) directory(path string, offset uint32, depth int) error {
	if depth > deepest {
		return errors.Newf("%s is more than %d directories deep", path, deepest)
	}
	size := uint32(len(r.tiff))
	if offset+2 < offset || offset+2 > size {
		return errors.Newf("%s is at byte %d of a TIFF of %d", path, offset, size)
	}
	count := uint32(r.order.Uint16(r.tiff[offset:]))
	if offset+2+count*12 > size {
		return errors.Newf("%s says it holds %d tags, and the TIFF ends before them", path, count)
	}
	for i := uint32(0); i < count; i++ {
		entry := r.tiff[offset+2+i*12 : offset+2+i*12+12]
		tag, kind, n := r.order.Uint16(entry), r.order.Uint16(entry[2:]), r.order.Uint32(entry[4:])
		if kind == 0 || int(kind) >= len(sizes) {
			continue
		}
		length := uint64(sizes[kind]) * uint64(n)
		value := entry[8:12]
		if length > 4 {
			at := uint64(r.order.Uint32(entry[8:]))
			if at+length > uint64(size) {
				return errors.Newf("tag 0x%04X of %s says its value is past the end of the TIFF", tag, path)
			}
			value = r.tiff[at : at+length]
		} else {
			value = value[:length]
		}
		if child, points := children[path][tag]; points {
			if len(value) < 4 {
				return errors.Newf("tag 0x%04X of %s points at no directory", tag, path)
			}
			if err := r.directory(path+"/"+child, r.order.Uint32(value), depth+1); err != nil {
				return err
			}
			continue
		}
		if path == "IFD/Exif" && tag == makerNote && bytes.HasPrefix(value, appleMakerNote) {
			// 「[Fable 5.2] What does not read of Apple's note leaves the EXIF around it standing.」
			apple := reading{tiff: value, order: binary.BigEndian, tags: r.tags}
			if err := apple.directory(applePath, uint32(len(appleMakerNote)), depth+1); err == nil {
				continue
			}
		}
		said := r.said(tag, kind, value)
		if said == "" {
			continue
		}
		r.tags[path+"/"+nameOf(path, tag)] = said
	}
	return nil
}

// 「[Fable 5.2] makerNote is the EXIF tag a camera's maker keeps its own tags in. Apple's begins with」
// 「[Fable 5.2] its name, a version and the byte order, and is a directory of tags after that, each」
// 「[Fable 5.2] value placed from where the note begins.」
const (
	makerNote = 0x927C
	applePath = "IFD/Exif/MakerNote/Apple"
)

var appleMakerNote = []byte("Apple iOS\x00\x00\x01MM")

// 「[Fable 5.2] nameOf is the name the EXIF standard gives a tag, or its number where this」
// 「[Fable 5.2] package knows no name for it.」
func nameOf(path string, tag uint16) string {
	names := tagNames
	switch path {
	case "IFD/GPSInfo":
		names = gpsNames
	case applePath:
		names = appleNames
	}
	if name, known := names[tag]; known {
		return name
	}
	return fmt.Sprintf("0x%04X", tag)
}

// 「[Fable 5.2] The most numbers of one tag that are written out.」
const mostNumbers = 16

// 「[Fable 5.2] said is the value of a tag as text: text as it stands, numbers by a space between,」
// 「[Fable 5.2] a fraction as "1/120". More than four bytes that are no text are said by how many they are.」
func (r reading) said(tag, kind uint16, value []byte) string {
	switch kind {
	case 2:
		return text(value)
	case 7:
		// 「[Fable 5.2] UserComment says in its first eight bytes how the rest is written.」
		if tag == 0x9286 && len(value) >= 8 {
			value = value[8:]
		}
		if said := text(value); said != "" || len(value) == 0 {
			return said
		}
		if len(value) > 4 {
			return fmt.Sprintf("%d bytes", len(value))
		}
		kind = 1
	}
	size := int(sizes[kind])
	var numbers []string
	for at := 0; at+size <= len(value) && len(numbers) < mostNumbers; at += size {
		one := value[at : at+size]
		switch kind {
		case 1:
			numbers = append(numbers, fmt.Sprint(one[0]))
		case 6:
			numbers = append(numbers, fmt.Sprint(int8(one[0])))
		case 3:
			numbers = append(numbers, fmt.Sprint(r.order.Uint16(one)))
		case 8:
			numbers = append(numbers, fmt.Sprint(int16(r.order.Uint16(one))))
		case 4:
			numbers = append(numbers, fmt.Sprint(r.order.Uint32(one)))
		case 9:
			numbers = append(numbers, fmt.Sprint(int32(r.order.Uint32(one))))
		case 5:
			numbers = append(numbers, fmt.Sprintf("%d/%d", r.order.Uint32(one), r.order.Uint32(one[4:])))
		case 10:
			numbers = append(numbers, fmt.Sprintf("%d/%d", int32(r.order.Uint32(one)), int32(r.order.Uint32(one[4:]))))
		}
	}
	return strings.Join(numbers, " ")
}

// 「[Fable 5.2] text is value as the text it is, or nothing where it is no text.」
func text(value []byte) string {
	value = bytes.TrimRight(value, "\x00")
	for _, b := range value {
		if b < 0x20 && b != '\n' && b != '\r' && b != '\t' {
			return ""
		}
	}
	if !strings.Contains(strings.ToValidUTF8(string(value), "\x00"), "\x00") {
		return strings.TrimSpace(string(value))
	}
	return ""
}
