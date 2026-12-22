package result

import (
	"bytes"
	"encoding/json/jsontext"
	"math"
	"strconv"
)

const (
	minPlainFloat = 1e-5
	maxPlainFloat = 1e16
)

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func isNumber(text []byte) bool {
	return len(text) > 0 && jsontext.Value(text).Kind() == jsontext.KindNumber &&
		isDigit(text[len(text)-1]) && (text[0] == '-' || isDigit(text[0])) &&
		jsontext.Value(text).IsValid()
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func appendNumber(dst, literal []byte) []byte {
	if !bytes.ContainsAny(literal, ".eE") && fitsInteger(literal) {
		return append(dst, literal...)
	}
	v, err := strconv.ParseFloat(string(literal), 64)
	if err != nil {
		return append(dst, literal...)
	}
	return appendFloat(dst, v)
}

func fitsInteger(literal []byte) bool {
	if literal[0] != '-' {
		_, err := strconv.ParseUint(string(literal), 10, 64)
		return err == nil
	}
	v, err := strconv.ParseInt(string(literal), 10, 64)
	return err == nil && v != 0
}

func appendFloat(dst []byte, v float64) []byte {
	start := len(dst)
	if abs := math.Abs(v); abs == 0 || (minPlainFloat <= abs && abs < maxPlainFloat) {
		dst = strconv.AppendFloat(dst, v, 'f', -1, 64)
		if bytes.IndexByte(dst[start:], '.') < 0 {
			dst = append(dst, ".0"...)
		}
		return dst
	}
	dst = strconv.AppendFloat(dst, v, 'e', -1, 64)
	tens := len(dst) - 2
	if dst[tens] != '0' || isDigit(dst[tens-1]) {
		return dst
	}
	return append(dst[:tens], dst[tens+1])
}
