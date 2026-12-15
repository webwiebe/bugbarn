package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A settings number reaches the store as a string. The conversion used to trim
// trailing zeros off the digits, so 60 became "6" and 10 became "1".
func TestDecodeStringMapKeepsTheDigitsOfANumber(t *testing.T) {
	t.Parallel()
	body := `{"a":60,"b":10,"c":0,"d":1.5,"e":100,"f":0.25,"g":-30,"h":"x","i":true,"j":null}`
	req := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(body))
	got, err := decodeStringMap(httptest.NewRecorder(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": "60", "b": "10", "c": "0", "d": "1.5", "e": "100", "f": "0.25", "g": "-30", "h": "x", "i": "true", "j": ""}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %q, want %q", k, got[k], w)
		}
	}
}
