// 「[Fable 5.2] Package quicktimetest makes QuickTime files that carry metadata keys, for tests.」
package quicktimetest

import "encoding/binary"

func box(kind string, body ...[]byte) []byte {
	size := 8
	for _, part := range body {
		size += len(part)
	}
	out := binary.BigEndian.AppendUint32(nil, uint32(size))
	out = append(out, kind...)
	for _, part := range body {
		out = append(out, part...)
	}
	return out
}

// 「[Fable 5.2] Saying is a QuickTime movie of two seconds that carries the keys given, each as text,」
// 「[Fable 5.2] in the order given: a name, then what it says. A phone writes "com.apple.quicktime.make" as "Apple".」
func Saying(keysAndValues ...string) []byte {
	be := binary.BigEndian
	names := be.AppendUint32([]byte{0, 0, 0, 0}, uint32(len(keysAndValues)/2))
	var items []byte
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		names = be.AppendUint32(names, uint32(8+len(keysAndValues[i])))
		names = append(names, "mdta"...)
		names = append(names, keysAndValues[i]...)
		// 「[Fable 5.2] An item is named by the number of its key, and holds its value as UTF-8 text.」
		data := box("data", []byte{0, 0, 0, 1, 0, 0, 0, 0}, []byte(keysAndValues[i+1]))
		items = append(items, box(string(be.AppendUint32(nil, uint32(i/2+1))), data)...)
	}
	// 「[Fable 5.2] The movie's header: a timescale of 600 and a duration of 1200, two seconds.」
	header := make([]byte, 100)
	be.PutUint32(header[12:], 600)
	be.PutUint32(header[16:], 1200)
	handler := append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, "mdta"...)
	handler = append(handler, make([]byte, 13)...)
	movie := box("moov",
		box("mvhd", header),
		box("meta", box("hdlr", handler), box("keys", names), box("ilst", items)),
	)
	file := box("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	file = append(file, box("mdat", []byte("then the pictures"))...)
	return append(file, movie...)
}
