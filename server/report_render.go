package server

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"strings"

	"github.com/teranos/QNTX/plugin/grpc/services"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] The weekly report as a mail (ADR-042): the node under its own name, then its」
// 「[Fable 5.2] week as three chronographs, each a picture the html shows inline. A mail」
// 「[Fable 5.2] shows no SVG. The text beside it names the charts and says what is not in」
// 「[Fable 5.2] them: a chart has no text to be.」

// 「[Fable 5.2] renderReport is the mail the report is sent as. A chart that is not drawn」
// 「[Fable 5.2] says why where it would have stood, and the mail still goes out.」
func renderReport(ctx context.Context, r Report, draw chartDrawer) (services.NodeMail, error) {
	ink, err := services.MailGraphColours()
	if err != nil {
		return services.NodeMail{}, err
	}
	charts := r.charts(fmt.Sprintf("#%02x%02x%02x", ink.Background.R, ink.Background.G, ink.Background.B))

	var images []services.InlineImage
	sections := []services.MailSection{{Title: r.Name, Rows: []services.MailRow{{Label: "DID:", Value: r.Node, Key: true}}}}
	for i := range charts {
		c := &charts[i]
		if c.chart == nil && len(c.said) == 0 {
			continue
		}
		section := services.MailSection{Title: c.title}
		if c.chart != nil {
			picture, height, err := pictureOf(ctx, draw, c.chart)
			if err != nil {
				c.said = append([]string{"This chart is not drawn: " + err.Error()}, c.said...)
				c.chart = nil
			} else {
				images = append(images, services.InlineImage{ContentID: c.id, ContentType: "image/png", FileName: c.id + ".png", Data: picture})
				// 「[Fable 5.2] The picture carries its own title.」
				section.Headless = true
				section.HTML = fmt.Sprintf(`<img src="cid:%s" width="%d" height="%d" alt="%s" style="display:block;width:100%%;max-width:%dpx;height:auto;margin:0 0 4px">`,
					c.id, chartWidth, height, c.title, chartWidth)
			}
		}
		for _, line := range c.said {
			section.Rows = append(section.Rows, said(line))
		}
		sections = append(sections, section)
	}
	sections = append(sections, linkedSections(r.Linked)...)

	title := "QNTX week " + r.Window.Start.UTC().Format("2006-01-02 15:04") + " to " + r.Window.End.UTC().Format("2006-01-02 15:04") + " UTC"
	html, err := services.DrawMail(services.MailWindow{TitleAlone: true, Title: title, Sections: sections})
	if err != nil {
		return services.NodeMail{}, err
	}
	start, end := r.Window.Start.UTC().Format("2006-01-02"), r.Window.End.UTC().Format("2006-01-02")
	return services.NodeMail{
		Name:    reportHandlerName,
		Subject: "QNTX week " + start + " to " + end,
		Bodies:  []services.MailBody{services.HTMLBody(html), services.TextBody(renderReportText(title, r, charts))},
		Inline:  images,
	}, nil
}

// 「[Fable 5.2] pictureOf is a chart drawn, and how tall the mail shows it at the width it」
// 「[Fable 5.2] shows every chart. What came back is read as the PNG it has to be.」
func pictureOf(ctx context.Context, draw chartDrawer, chart map[string]any) ([]byte, int, error) {
	picture, err := draw(ctx, chart)
	if err != nil {
		return nil, 0, err
	}
	size, err := png.DecodeConfig(bytes.NewReader(picture))
	if err != nil {
		return nil, 0, errors.Wrapf(err, "what was drawn is %d bytes that are not a PNG", len(picture))
	}
	if size.Width == 0 {
		return nil, 0, errors.New("what was drawn is a PNG with no width")
	}
	return picture, size.Height * chartWidth / size.Width, nil
}

func said(err string) services.MailRow {
	return services.MailRow{Value: err, Unlabelled: true, State: services.RowUnwell}
}

func none() services.MailRow {
	return services.MailRow{Value: "None.", Unlabelled: true, State: services.RowNote}
}

// linkedSections is what the linked subsystems said, each section as it was
// handed over. A subsystem that failed is said under its name.
func linkedSections(parts []linkedPart) []services.MailSection {
	var sections []services.MailSection
	for _, part := range parts {
		for _, handed := range part.Sections {
			s := services.MailSection{Title: handed.Title}
			if len(handed.Rows) == 0 {
				s.Rows = []services.MailRow{none()}
			}
			for _, row := range handed.Rows {
				s.Rows = append(s.Rows, services.MailRow{Label: row.Label, Value: row.Value, Unlabelled: row.Label == ""})
			}
			sections = append(sections, s)
		}
		if part.Err != "" {
			sections = append(sections, services.MailSection{Title: "From " + part.Subsystem, Rows: []services.MailRow{said(part.Err)}})
		}
	}
	return sections
}

// 「[Fable 5.2] renderReportText is the mail for a client that shows no html: which charts」
// 「[Fable 5.2] the html holds, what is not in them, and what the linked subsystems said.」
func renderReportText(title string, r Report, charts []reportChart) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("%s", title)
	w("%s", r.Name)
	w("%s", r.Node)
	for _, c := range charts {
		if c.chart == nil && len(c.said) == 0 {
			continue
		}
		w("\n%s", c.title)
		if c.chart != nil {
			w("  A chart, in this mail's html.")
		}
		for _, line := range c.said {
			w("  %s", line)
		}
	}
	for _, part := range r.Linked {
		for _, handed := range part.Sections {
			w("\n%s", handed.Title)
			if len(handed.Rows) == 0 {
				w("  None.")
			}
			for _, row := range handed.Rows {
				if row.Label == "" {
					w("  %s", row.Value)
				} else {
					w("  %s %s", row.Label, row.Value)
				}
			}
		}
		if part.Err != "" {
			w("\nFrom %s", part.Subsystem)
			w("  %s", part.Err)
		}
	}
	return b.String()
}
