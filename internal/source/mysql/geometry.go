package mysql

import (
	"encoding/binary"
	"errors"
	"math"
	"strconv"

	"github.com/stubbedev/ds-mcp/internal/result"
)

const (
	referenceSystemBytes = 4
	countBytes           = 4
	coordinateBytes      = 8
	coordinateBits       = 64
	maxGeometryDepth     = 32
	littleEndian         = 1
)

// The codes of Well-Known Binary.
const (
	_ uint32 = iota
	point
	lineString
	polygon
	multiPoint
	multiLineString
	multiPolygon
	collection
)

var shapeNames = map[uint32]string{
	point:           "POINT",
	lineString:      "LINESTRING",
	polygon:         "POLYGON",
	multiPoint:      "MULTIPOINT",
	multiLineString: "MULTILINESTRING",
	multiPolygon:    "MULTIPOLYGON",
	collection:      "GEOMETRYCOLLECTION",
}

var errGeometry = errors.New("the server sent a malformed geometry")

// writeGeometry writes Well-Known Text, as ST_AsText does.
func writeGeometry(out *result.Encoder, raw []byte) error {
	if len(raw) < referenceSystemBytes {
		return errGeometry
	}
	g := geometryReader{rest: raw[referenceSystemBytes:]}
	g.shape(named, maxGeometryDepth)
	if g.failed || len(g.rest) > 0 {
		return errGeometry
	}
	out.String(string(g.text))
	return nil
}

type geometryReader struct {
	rest   []byte
	text   []byte
	order  binary.ByteOrder
	failed bool
}

type naming uint8

const (
	named naming = iota
	unnamed
)

func (g *geometryReader) take(n int) []byte {
	if g.failed || len(g.rest) < n {
		g.failed = true
		return make([]byte, n)
	}
	taken := g.rest[:n]
	g.rest = g.rest[n:]
	return taken
}

func (g *geometryReader) shape(name naming, depth int) {
	g.order = binary.BigEndian
	if g.take(1)[0] == littleEndian {
		g.order = binary.LittleEndian
	}
	kind := g.order.Uint32(g.take(countBytes))
	if _, known := shapeNames[kind]; !known || depth == 0 {
		g.failed = true
		return
	}
	if name == named {
		g.text = append(g.text, shapeNames[kind]...)
	}
	switch kind {
	case point:
		g.text = append(g.text, '(')
		g.point()
		g.text = append(g.text, ')')
	case lineString:
		g.list(g.point)
	case polygon:
		g.list(func() { g.list(g.point) })
	case collection:
		g.list(func() { g.shape(named, depth-1) })
	default:
		g.list(func() { g.shape(unnamed, depth-1) })
	}
}

func (g *geometryReader) point() {
	g.coordinate()
	g.text = append(g.text, ' ')
	g.coordinate()
}

func (g *geometryReader) coordinate() {
	v := math.Float64frombits(g.order.Uint64(g.take(coordinateBytes)))
	g.text = strconv.AppendFloat(g.text, v, 'g', -1, coordinateBits)
}

func (g *geometryReader) list(item func()) {
	count := g.order.Uint32(g.take(countBytes))
	if count == 0 {
		g.text = append(g.text, " EMPTY"...)
		return
	}
	g.text = append(g.text, '(')
	for i := uint32(0); i < count && !g.failed; i++ {
		if i > 0 {
			g.text = append(g.text, ',')
		}
		item()
	}
	g.text = append(g.text, ')')
}
