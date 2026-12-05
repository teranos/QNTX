// 「[Fable 5.2] Package exif reads the EXIF an asset carries.」
package exif

import (
	"sort"
	"strings"

	goexif "github.com/dsoprea/go-exif/v3"
	errors "github.com/teranos/sacred-error"
)

// "know everythign that is possible to know about it, and then based on that data, decide what else we want to do,"
// "but its simpe exif in this case, why hide the technology"

// 「[Fable 5.2] Of is every EXIF tag content carries, by where it stands: "IFD0/Model" is」
// "iPhone 14 Pro". An asset without EXIF has none, and that is no error.
func Of(content []byte) (map[string]string, error) {
	tags := map[string]string{}
	raw, err := goexif.SearchAndExtractExif(content)
	if errors.Is(err, goexif.ErrNoExif) {
		return tags, nil
	}
	if err != nil {
		return tags, errors.Wrap(err, "the EXIF was not found in the bytes")
	}
	read, _, err := goexif.GetFlatExifDataUniversalSearch(raw, nil, true)
	if err != nil {
		return tags, errors.Wrap(err, "the EXIF did not read")
	}
	for _, tag := range read {
		if tag.TagName == "" || tag.ChildIfdPath != "" {
			continue
		}
		said := strings.TrimSpace(tag.FormattedFirst)
		if text, ok := tag.Value.(string); ok {
			said = strings.TrimSpace(text)
		}
		if said == "" {
			continue
		}
		tags[tag.IfdPath+"/"+tag.TagName] = said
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
