package redis

import (
	"encoding/base64"
	"regexp"
	"strconv"
	"unicode/utf8"

	"github.com/KingPin-1/db-work/internal/jsv"
)

type Bytes []byte

func EncodeBytes(v Bytes, maxText int) (value any, shortened bool) {
	if utf8.Valid([]byte(v)) {
		s := string(v)
		if maxText > 0 {
			n := jsv.UTF16Len(s)
			if n > maxText {
				return jsv.Obj("db_work_shortened", jsv.Obj("prefix", jsv.UTF16Prefix(s, maxText), "length", n)), true
			}
		}
		return s, false
	}
	if maxText > 0 && len(v) > maxText {
		return jsv.Obj("db_work_shortened", jsv.Obj("type", "binary", "length", len(v))), true
	}
	return jsv.Obj("base64", base64.StdEncoding.EncodeToString(v)), false
}

const maxSafeInteger = 1<<53 - 1

func observedInteger(n int64) any {
	if n > maxSafeInteger || n < -maxSafeInteger {
		return strconv.FormatInt(n, 10)
	}
	return float64(n)
}

var scorePattern = regexp.MustCompile(`^[+-]?(?:inf|(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?)$`)
