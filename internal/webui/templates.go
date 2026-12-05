// SPDX-License-Identifier: AGPL-3.0-or-later

package webui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:generate go run ./genzones $GOROOT/lib/time/zoneinfo.zip zones.txt

var funcs = template.FuncMap{
	"num":      num,
	"nump":     func(p *float64) string { return orDash(p, num) },
	"intp":     func(p *int) string { return orDash(p, strconv.Itoa) },
	"deref":    deref,
	"yes":      func(p *bool) bool { return p != nil && *p },
	"pos":      func(p *float64) bool { return p != nil && *p > 0 },
	"join":     strings.Join,
	"title":    title,
	"metric":   metricLabel,
	"time":     localTime,
	"timep":    func(p *time.Time) string { return orDash(p, localTime) },
	"json":     func(raw json.RawMessage) string { return string(raw) },
	"contains": slices.Contains[[]string],
	"signed": func(v float64) string {
		if v > 0 {
			return "+" + num(v)
		}
		return num(v)
	},
}

func orDash[T any](p *T, f func(T) string) string {
	if p == nil {
		return "—"
	}
	return f(*p)
}

// num formats a number with thousands separators, and one decimal unless
// it is whole.
func num(v float64) string {
	neg := v < 0
	v = math.Abs(v)
	s := strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if frac != "" && v < 1000 {
		b.WriteString("." + frac)
	}
	if neg && b.String() != "0" {
		return "-" + b.String()
	}
	return b.String()
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.ReplaceAll(s[1:], "_", " ")
}

func metricLabel(m string) string {
	for _, o := range metricOptions {
		if o.Value == m {
			return o.Label
		}
	}
	return m
}

// parseTemplates parses each page with the shared layout.
func parseTemplates() (map[string]*template.Template, error) {
	files, err := fs.Glob(assets, "templates/pages/*.html")
	if err != nil {
		return nil, err
	}
	pages := map[string]*template.Template{}
	for _, f := range files {
		t, err := template.New("").Funcs(funcs).ParseFS(assets, "templates/layout.html", f)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", f, err)
		}
		pages[strings.TrimSuffix(path.Base(f), ".html")] = t
	}
	return pages, nil
}

// zoneNames lists the IANA time zones offered in settings, generated from
// Go's zoneinfo by genzones.
func zoneNames() []string {
	f, err := assets.Open("zones.txt")
	if err != nil {
		panic(err)
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}
