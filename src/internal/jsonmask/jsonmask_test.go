package jsonmask

import "testing"

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		`{"repository":"r","token":"abc","n":1.50}`:                   `{"repository":"r","token":"[masked]","n":1.50}`,
		`{"b":2,"a":{"Password":{"x":[1,{"y":2}]},"list":[1,"<a>"]}}`: `{"b":2,"a":{"Password":"[masked]","list":[1,"<a>"]}}`,
		`[{"api_key":null},{"k":true}] `:                              `[{"api_key":"[masked]"},{"k":true}]`,
		`{}`:                                                          `{}`,
		`[]`:                                                          `[]`,
		`"s"`:                                                         `"s"`,
	} {
		got, err := Mask([]byte(in))
		if err != nil || string(got) != want {
			t.Errorf("Mask(%s) = %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{``, `{"a":`, `{"a":1} {"b":2}`, `plain text`} {
		if got, err := Mask([]byte(in)); err == nil {
			t.Errorf("Mask(%q) = %s, want an error", in, got)
		}
	}
}
