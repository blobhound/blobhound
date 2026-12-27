package client

import (
	"net/http"
	"strings"
	"testing"
)

func TestVerificationErrors(t *testing.T) {
	for _, status := range []int{400, 409, 422, 429, 503} {
		c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "sensitive response", status)
		}))
		for _, err := range []error{c.RequestCode(t.Context(), "sensitive@example.org"), c.VerifyCode(t.Context(), "01234567")} {
			if err == nil || strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), "01234567") {
				t.Error("unsafe diagnostic")
			}
		}
	}
	if !strings.Contains(httpError(428).Error(), "blobhound verify") {
		t.Error("missing verification instructions")
	}
}
