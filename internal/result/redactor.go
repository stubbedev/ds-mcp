package result

type Action uint8

const (
	Keep Action = iota
	Mask
	Drop
)

type Redactor interface {
	Column(tables []string, name string) Action
	Text(s string) (masked string, changed bool)
	Mask(value []byte) string
}
