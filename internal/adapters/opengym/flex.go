// SPDX-License-Identifier: AGPL-3.0-or-later

package opengym

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
)

// num is a JSON value read as JavaScript's Number(v) || 0: numbers and
// numeric strings as themselves, true as 1, anything else as 0.
type num float64

func (n *num) UnmarshalJSON(b []byte) error {
	*n = 0
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case string:
		f, _ = strconv.ParseFloat(strings.TrimSpace(x), 64)
	case bool:
		if x {
			f = 1
		}
	}
	if !math.IsNaN(f) && !math.IsInf(f, 0) {
		*n = num(f)
	}
	return nil
}

// flexString reads a string or a number as a string; anything else as "".
type flexString string

func (s *flexString) UnmarshalJSON(b []byte) error {
	*s = ""
	b = bytes.TrimSpace(b)
	var str string
	if json.Unmarshal(b, &str) == nil {
		*s = flexString(str)
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) == nil {
		*s = flexString(n.String())
	}
	return nil
}

// flexList reads one string or an array of them, skipping other values.
type flexList []string

func (l *flexList) UnmarshalJSON(b []byte) error {
	*l = flexList{}
	var one flexString
	if err := one.UnmarshalJSON(b); err == nil && one != "" {
		*l = flexList{string(one)}
		return nil
	}
	var many []json.RawMessage
	if json.Unmarshal(b, &many) != nil {
		return nil
	}
	for _, raw := range many {
		var s flexString
		if _ = s.UnmarshalJSON(raw); s != "" {
			*l = append(*l, string(s))
		}
	}
	return nil
}

func sortStrings(s []string) { slices.Sort(s) }
