package core

import (
	"reflect"
	"testing"
)

func TestSearchTerms(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"pgx driver", []string{"pgx", "driver"}},
		{"Решения по миграциям!", []string{"решени", "по", "миграц"}},
		{"a b -- ; DROP TABLE x", []string{"drop", "table"}},
		{"foo:* | bar & 'baz'", []string{"foo", "bar", "baz"}},
		{"pgx pgx PGX", []string{"pgx"}},
		{"!!", nil},
	}
	for _, c := range cases {
		if got := searchTerms(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("searchTerms(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	if q := tsquery([]string{"a1", "b2"}, " & "); q != "'a1':* & 'b2':*" {
		t.Errorf("tsquery = %q", q)
	}
}
