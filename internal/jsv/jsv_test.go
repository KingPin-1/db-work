package jsv

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

type vectors struct {
	Numbers []struct {
		Bits      string  `json:"bits"`
		String    string  `json:"string"`
		JSON      string  `json:"json"`
		Fixed1    *string `json:"fixed1"`
		IsInteger bool    `json:"isInteger"`
	} `json:"numbers"`
	Strings []struct {
		Value string `json:"value"`
		JSON  string `json:"json"`
	} `json:"strings"`
	KeyOrder []struct {
		Text      string   `json:"text"`
		Keys      []string `json:"keys"`
		Stringify string   `json:"stringify"`
	} `json:"keyOrder"`
}

func loadVectors(t *testing.T) vectors {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNumbers(t *testing.T) {
	for _, v := range loadVectors(t).Numbers {
		b, _ := hex.DecodeString(v.Bits)
		f := math.Float64frombits(binary.LittleEndian.Uint64(b))
		if got := NumberString(f); got != v.String {
			t.Errorf("NumberString(%v) = %q, want %q", f, got, v.String)
		}
		if got := string(Marshal(f)); got != v.JSON {
			t.Errorf("Marshal(%v) = %q, want %q", f, got, v.JSON)
		}
		if v.Fixed1 != nil && v.IsInteger && ToFixed1(f) != *v.Fixed1 {
			t.Errorf("ToFixed1(%v) = %q, want %q", f, ToFixed1(f), *v.Fixed1)
		}
		if IsInteger(f) != v.IsInteger {
			t.Errorf("IsInteger(%v)", f)
		}
	}
}

func TestStrings(t *testing.T) {
	for _, v := range loadVectors(t).Strings {
		if got := Quote(v.Value); got != v.JSON {
			t.Errorf("Quote(%q) = %s, want %s", v.Value, got, v.JSON)
		}
	}
}

func TestKeyOrder(t *testing.T) {
	for _, v := range loadVectors(t).KeyOrder {
		tree, err := Parse(v.Text)
		if err != nil {
			t.Fatal(err)
		}
		o := Reorder(tree).(*Object)
		if got := o.Keys(); len(got) != len(v.Keys) {
			t.Errorf("%s keys %v, want %v", v.Text, got, v.Keys)
		} else {
			for i := range got {
				if got[i] != v.Keys[i] {
					t.Errorf("%s keys %v, want %v", v.Text, got, v.Keys)
					break
				}
			}
		}
		if got := string(Marshal(o)); got != v.Stringify {
			t.Errorf("%s stringify %s, want %s", v.Text, got, v.Stringify)
		}
	}
}

func TestJSConversions(t *testing.T) {
	for in, want := range map[string]float64{"": 0, " 12 ": 12, "0x1F": 31, "0b11": 3, "0o17": 15, "1e3": 1000, ".5": 0.5, "5.": 5, "+5": 5, "-0x10": NaN, "abc": NaN, "1_0": NaN, "Infinity": math.Inf(1), " 7 ": 7} {
		got := ToNumber(in)
		if got != want && !(math.IsNaN(got) && math.IsNaN(want)) {
			t.Errorf("ToNumber(%q) = %v, want %v", in, got, want)
		}
	}
	for in, want := range map[string]float64{"1.5abc": 1.5, " .5e1x": 5, "abc": NaN, "-Infinityx": math.Inf(-1), "0x10": 0, "1e": 1, "-0": math.Copysign(0, -1)} {
		got := ParseFloat(in)
		if got != want && !(math.IsNaN(got) && math.IsNaN(want)) || math.Signbit(got) != math.Signbit(want) {
			t.Errorf("ParseFloat(%q) = %v, want %v", in, got, want)
		}
	}
	for in, want := range map[float64]int32{4.9: 4, -4.9: -4, 4294967297: 1, 2147483648: -2147483648, math.Inf(1): 0} {
		if got := ToInt32(in); got != want {
			t.Errorf("ToInt32(%v) = %d, want %d", in, got, want)
		}
	}
	if UTF16Len("a😀") != 3 || UTF16Prefix("😀😀", 3) != "😀" || UTF16Prefix("ab", 5) != "ab" {
		t.Error("UTF-16 helpers")
	}
	if got := string(MarshalIndent(Obj("a", []any{1.0, Obj()}, "b", []any{}))); got != "{\n  \"a\": [\n    1,\n    {}\n  ],\n  \"b\": []\n}" {
		t.Errorf("MarshalIndent: %q", got)
	}
}
