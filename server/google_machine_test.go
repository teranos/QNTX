package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func machineAnswers(t *testing.T, status int, body string) {
	t.Helper()
	was := googleMachine
	at := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Metadata-Flavor") != "Google" {
			t.Errorf("asked without Metadata-Flavor, which Google refuses")
		}
		if r.URL.Path != "/computeMetadata/v1/instance/service-accounts/default/token" {
			t.Errorf("asked %s", r.URL.Path)
		}
		w.WriteHeader(status)
		if _, err := w.Write([]byte(body)); err != nil {
			t.Error(err)
		}
	}))
	googleMachine = at.URL
	t.Cleanup(func() { googleMachine = was; at.Close() })
}

func TestAMachineAtGoogleGivesTheNodeItsAccount(t *testing.T) {
	machineAnswers(t, http.StatusOK, `{"access_token":"ya29.machine","expires_in":3599,"token_type":"Bearer"}`)
	token, err := googleMachineToken(t.Context())
	if err != nil || token != "ya29.machine" {
		t.Fatalf("token = %q, %v", token, err)
	}
}

func TestAMachineWithoutAnAccountSaysSo(t *testing.T) {
	machineAnswers(t, http.StatusNotFound, "no service account")
	_, err := googleMachineToken(t.Context())
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "no service account") {
		t.Fatalf("err = %v, want what the machine answered", err)
	}
}

func TestAnAnswerThatIsNoTokenIsNotRepeated(t *testing.T) {
	machineAnswers(t, http.StatusOK, `ya29.secret`)
	_, err := googleMachineToken(t.Context())
	if err == nil || strings.Contains(err.Error(), "ya29") {
		t.Fatalf("err = %v, want one without what was answered", err)
	}
}
