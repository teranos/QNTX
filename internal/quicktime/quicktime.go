// 「[Fable 5.2] Package quicktime reads what a QuickTime or MP4 file says of itself: the metadata」
// 「[Fable 5.2] keys a phone writes into a video, which is where a video says what it is.」
package quicktime

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	errors "github.com/teranos/sacred-error"
)

// "listen, if there's screenshot and photograph, there is also video, and other things,"

// 「[Fable 5.2] The most bytes of one atom that are read into memory: the atoms that hold metadata」
// 「[Fable 5.2] are small, and the one that holds the pictures is never read.」
const mostRead = 4 << 20

// 「[Fable 5.2] Of is every metadata key the file carries, by its name, with what it says:」
// 「[Fable 5.2] "com.apple.quicktime.make" is "Apple". A key of a track stands under "trak/".」
// 「[Fable 5.2] "ftyp" is the brand the file names itself by, and "duration" its length in seconds.」
// 「[Fable 5.2] A file that is no QuickTime or MP4 has none, and that is no error.」
func Of(file io.ReaderAt, size int64) (map[string]string, error) {
	keys := map[string]string{}
	top, err := atomsIn(file, 0, size)
	if len(top) == 0 || top[0].kind != "ftyp" {
		return keys, nil
	}
	if err != nil {
		return keys, errors.Wrap(err, "the atoms of the file did not read")
	}
	if brand, err := read(file, top[0].body, 4); err == nil {
		keys["ftyp"] = strings.TrimSpace(string(brand))
	}
	for _, a := range top {
		if a.kind != "moov" {
			continue
		}
		if err := movie(file, a, keys); err != nil {
			return keys, errors.Wrap(err, "the metadata of the movie did not read")
		}
	}
	return keys, nil
}

// 「[Fable 5.2] Names is each key, sorted: one order to show them in.」
func Names(keys map[string]string) []string {
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// 「[Fable 5.2] atom is one box of the file: its four-letter kind, and where its content is.」
type atom struct {
	kind string
	body int64
	end  int64
}

// 「[Fable 5.2] atomsIn is the atoms that stand one after another from start to end.」
func atomsIn(file io.ReaderAt, start, end int64) ([]atom, error) {
	var found []atom
	for at := start; at+8 <= end; {
		head, err := read(file, at, 8)
		if err != nil {
			return found, err
		}
		length, body := int64(binary.BigEndian.Uint32(head)), at+8
		switch length {
		case 0:
			length = end - at
		case 1:
			wide, err := read(file, at+8, 8)
			if err != nil {
				return found, err
			}
			length, body = int64(binary.BigEndian.Uint64(wide)), at+16
		}
		if length < body-at || at+length > end {
			return found, errors.Newf("the atom %q at byte %d says it is %d bytes, and what holds it ends at %d", head[4:8], at, length, end)
		}
		found = append(found, atom{kind: string(head[4:8]), body: body, end: at + length})
		at += length
	}
	return found, nil
}

func read(file io.ReaderAt, at, n int64) ([]byte, error) {
	if n < 0 || n > mostRead {
		return nil, errors.Newf("%d bytes at byte %d are more than the %d read of one atom", n, at, int64(mostRead))
	}
	buf := make([]byte, n)
	if _, err := file.ReadAt(buf, at); err != nil {
		return nil, errors.Wrapf(err, "%d bytes at byte %d did not read", n, at)
	}
	return buf, nil
}

// 「[Fable 5.2] movie reads the keys of the movie and of each of its tracks, and how long it is.」
func movie(file io.ReaderAt, moov atom, keys map[string]string) error {
	inside, err := atomsIn(file, moov.body, moov.end)
	if err != nil {
		return err
	}
	for _, a := range inside {
		switch a.kind {
		case "mvhd":
			length(file, a, keys)
		case "meta":
			if err := metadata(file, a, "", keys); err != nil {
				return err
			}
		case "trak":
			tracks, err := atomsIn(file, a.body, a.end)
			if err != nil {
				return err
			}
			for _, t := range tracks {
				if t.kind != "meta" {
					continue
				}
				if err := metadata(file, t, "trak/", keys); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// 「[Fable 5.2] length says how long the movie is, in seconds, from its header.」
func length(file io.ReaderAt, mvhd atom, keys map[string]string) {
	head, err := read(file, mvhd.body, min(mvhd.end-mvhd.body, 32))
	if err != nil || len(head) < 20 {
		return
	}
	var scale, ticks uint64
	switch {
	case head[0] == 0:
		scale, ticks = uint64(binary.BigEndian.Uint32(head[12:])), uint64(binary.BigEndian.Uint32(head[16:]))
	case len(head) >= 32:
		scale, ticks = uint64(binary.BigEndian.Uint32(head[20:])), binary.BigEndian.Uint64(head[24:])
	}
	if scale > 0 {
		keys["duration"] = fmt.Sprintf("%.3f", float64(ticks)/float64(scale))
	}
}

// 「[Fable 5.2] metadata reads a meta atom: the names of its keys, and what each says. In a」
// 「[Fable 5.2] QuickTime file its atoms follow at once; in an MP4 four bytes stand before them.」
func metadata(file io.ReaderAt, meta atom, under string, keys map[string]string) error {
	start := meta.body
	if probe, err := read(file, start, min(meta.end-start, 8)); err == nil && len(probe) == 8 {
		switch string(probe[4:8]) {
		case "hdlr", "keys", "ilst", "mhdr":
		default:
			start += 4
		}
	}
	inside, err := atomsIn(file, start, meta.end)
	if err != nil {
		return err
	}
	var names []string
	for _, a := range inside {
		if a.kind != "keys" {
			continue
		}
		table, err := read(file, a.body, a.end-a.body)
		if err != nil {
			return err
		}
		// 「[Fable 5.2] Four bytes of version, a count, then each key: its size, its namespace, its name.」
		for at := 8; at+8 <= len(table); {
			size := int(binary.BigEndian.Uint32(table[at:]))
			if size < 8 || at+size > len(table) {
				return errors.Newf("a key at byte %d of the keys says it is %d bytes", at, size)
			}
			names = append(names, string(table[at+8:at+size]))
			at += size
		}
	}
	for _, a := range inside {
		if a.kind != "ilst" {
			continue
		}
		items, err := atomsIn(file, a.body, a.end)
		if err != nil {
			return err
		}
		for _, item := range items {
			// 「[Fable 5.2] An item is named by the number of its key, counted from one.」
			index := int(binary.BigEndian.Uint32([]byte(item.kind)))
			if index < 1 || index > len(names) {
				continue
			}
			values, err := atomsIn(file, item.body, item.end)
			if err != nil {
				return err
			}
			for _, v := range values {
				if v.kind != "data" || v.end-v.body < 8 {
					continue
				}
				data, err := read(file, v.body, v.end-v.body)
				if err != nil {
					return err
				}
				if text := said(binary.BigEndian.Uint32(data), data[8:]); text != "" {
					keys[under+names[index-1]] = text
				}
			}
		}
	}
	return nil
}

// 「[Fable 5.2] said is a value as text, by the kind its data atom says it is: text as it stands,」
// 「[Fable 5.2] a number as the number. Bytes of another kind are said by how many they are.」
func said(kind uint32, value []byte) string {
	switch kind {
	case 1:
		return strings.TrimSpace(strings.ToValidUTF8(string(value), ""))
	case 23:
		if len(value) == 4 {
			return fmt.Sprint(math.Float32frombits(binary.BigEndian.Uint32(value)))
		}
	case 24:
		if len(value) == 8 {
			return fmt.Sprint(math.Float64frombits(binary.BigEndian.Uint64(value)))
		}
	case 21, 65, 66, 67, 74:
		switch len(value) {
		case 1:
			return fmt.Sprint(int8(value[0]))
		case 2:
			return fmt.Sprint(int16(binary.BigEndian.Uint16(value)))
		case 4:
			return fmt.Sprint(int32(binary.BigEndian.Uint32(value)))
		case 8:
			return fmt.Sprint(int64(binary.BigEndian.Uint64(value)))
		}
	case 22, 75, 76, 77, 78:
		switch len(value) {
		case 1:
			return fmt.Sprint(value[0])
		case 2:
			return fmt.Sprint(binary.BigEndian.Uint16(value))
		case 4:
			return fmt.Sprint(binary.BigEndian.Uint32(value))
		case 8:
			return fmt.Sprint(binary.BigEndian.Uint64(value))
		}
	}
	if len(value) == 0 {
		return ""
	}
	return fmt.Sprintf("%d bytes", len(value))
}
