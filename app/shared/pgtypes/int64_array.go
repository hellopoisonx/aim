package pgtypes

import (
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"
)

// Int64Array is a PostgreSQL bigint[] column value.
type Int64Array []int64

// Value implements driver.Valuer. A nil slice is written as SQL NULL so the
// column default applies.
func (a Int64Array) Value() (driver.Value, error) {
	if a == nil {
		return nil, nil
	}

	var b strings.Builder
	b.WriteByte('{')
	for i, elem := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(elem, 10))
	}
	b.WriteByte('}')

	return b.String(), nil
}

// Scan implements sql.Scanner.
func (a *Int64Array) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*a = nil
		return nil
	case []byte:
		return a.parse(string(v))
	case string:
		return a.parse(v)
	default:
		return fmt.Errorf("pgtypes: cannot scan %T into Int64Array", src)
	}
}

func (a *Int64Array) parse(src string) error {
	if len(src) < 2 || src[0] != '{' || src[len(src)-1] != '}' {
		return fmt.Errorf("pgtypes: unable to parse int array %q", src)
	}

	body := src[1 : len(src)-1]
	if strings.HasPrefix(body, "{") {
		return fmt.Errorf("pgtypes: multidimensional int arrays are not supported")
	}
	if body == "" {
		*a = Int64Array{}
		return nil
	}

	parts := strings.Split(body, ",")
	out := make(Int64Array, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		part = strings.Trim(part, `"`)
		if part == "" || part == "NULL" {
			return fmt.Errorf("pgtypes: unable to parse int array %q", src)
		}
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return fmt.Errorf("pgtypes: unable to parse int array %q: %w", src, err)
		}
		out = append(out, n)
	}

	*a = out
	return nil
}
