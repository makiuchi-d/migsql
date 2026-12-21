package pg

import "testing"

func TestUnqualify(t *testing.T) {
	tests := []struct {
		def, schema, exp string
	}{
		{"CREATE OR REPLACE PROCEDURE public.p(IN a integer)", "public", "CREATE OR REPLACE PROCEDURE p(IN a integer)"},
		{`CREATE OR REPLACE PROCEDURE "My Schema".p()`, "My Schema", "CREATE OR REPLACE PROCEDURE p()"},
		{"CREATE OR REPLACE PROCEDURE other.p()", "public", "CREATE OR REPLACE PROCEDURE other.p()"},
	}
	for _, test := range tests {
		if r := unqualify(test.def, test.schema); r != test.exp {
			t.Errorf("unqualify(%q, %q) = %q wants %q", test.def, test.schema, r, test.exp)
		}
	}
}
