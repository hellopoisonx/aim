package orm

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSearchDocumentHasNoBodyColumns(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeOf(SearchDocument{})
	forbidden := []string{"content", "text", "title", "snippet", "body"}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		name := strings.ToLower(field.Name)
		for _, word := range forbidden {
			require.NotContains(t, name, word, "search document must not persist body field %s", field.Name)
		}
	}
}
