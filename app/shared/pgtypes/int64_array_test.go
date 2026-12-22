package pgtypes

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInt64ArrayValue(t *testing.T) {
	cases := []struct {
		name string
		a    Int64Array
		want any
	}{
		{"nil is SQL NULL", nil, nil},
		{"empty array", Int64Array{}, "{}"},
		{"single element", Int64Array{42}, "{42}"},
		{"multiple elements", Int64Array{1, -2, 3000000000000}, "{1,-2,3000000000000}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.a.Value()
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestInt64ArrayScan(t *testing.T) {
	cases := []struct {
		name string
		src  any
		want Int64Array
	}{
		{"SQL NULL", nil, nil},
		{"empty array", []byte(`{}`), Int64Array{}},
		{"single element", []byte(`{42}`), Int64Array{42}},
		{"multiple elements", []byte(`{1,-2,3000000000000}`), Int64Array{1, -2, 3000000000000}},
		{"quoted elements", `{"1","2"}`, Int64Array{1, 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got Int64Array
			require.NoError(t, got.Scan(tc.src))
			require.Equal(t, tc.want, got)
		})
	}
}

func TestInt64ArrayScanRejectsInvalid(t *testing.T) {
	for _, src := range []any{42, []byte(`{1`), []byte(`{{1},{2}}`), []byte(`{x}`), []byte(`{NULL}`)} {
		var got Int64Array
		require.Error(t, got.Scan(src))
	}
}

func TestInt64ArrayRoundTrip(t *testing.T) {
	in := Int64Array{1, 2, 9999999999999}
	v, err := in.Value()
	require.NoError(t, err)

	var out Int64Array
	require.NoError(t, out.Scan(v))
	require.Equal(t, in, out)
}
