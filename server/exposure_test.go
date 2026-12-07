package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
	appcfg "github.com/teranos/QNTX/internal/config"
)

// A deployment on the park's public path. Everything the network can reach
// has to be answered for before the gate opens.
func publicAuth() appcfg.AuthConfig {
	return appcfg.AuthConfig{
		Enabled:        true,
		RPID:           "pond.example",
		RootIdentities: []string{"did:key:z6MkDuckDuckDuckDuckDuckDuckDuckDuckDuckDuck"},
		PublicOrigin:   "https://api.pond.example",
	}
}

// QuickDev compiles in no Tablet of Reach, so with auth on nobody could log in.
func TestQuickDevRefusesAuth(t *testing.T) {
	if err := refuseQuickDevAuth(true, appcfg.AuthConfig{Enabled: true}); err == nil {
		t.Fatal("QuickDev started with auth.enabled = true")
	}
	if err := refuseQuickDevAuth(true, appcfg.AuthConfig{}); err != nil {
		t.Fatalf("QuickDev refused auth.enabled = false: %v", err)
	}
	if err := refuseQuickDevAuth(false, appcfg.AuthConfig{Enabled: true}); err != nil {
		t.Fatalf("a node that is not QuickDev refused auth.enabled = true: %v", err)
	}
}

// The redirect_uri a provider delivers an authorization code to is built from
// this, and unset it used to be read off a header the caller wrote.
func TestPublicBindRefusesEmptyPublicOrigin(t *testing.T) {
	auth := publicAuth()
	auth.PublicOrigin = ""
	err := refusePublicDeploy("0.0.0.0", auth, "")
	if err == nil {
		t.Fatal("a public bind naming no public origin started")
	}
	if !strings.Contains(err.Error(), "auth.public_origin") {
		t.Fatalf("the refusal does not name auth.public_origin: %v", err)
	}
}

func TestLoopbackAsksForNothing(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "::1", "localhost"} {
		if err := refusePublicDeploy(addr, appcfg.AuthConfig{}, ""); err != nil {
			t.Fatalf("bind %q is loopback and answered %v", addr, err)
		}
	}
}

// An empty address is no address: it is not loopback, so it is held to what
// a public bind is held to.
func TestAnEmptyBindIsNotLoopback(t *testing.T) {
	if err := refusePublicDeploy("", appcfg.AuthConfig{}, ""); err == nil {
		t.Fatal("bind \"\" was read as loopback")
	}
}

func TestPublicBindRefusesAuthDisabled(t *testing.T) {
	auth := publicAuth()
	auth.Enabled = false
	err := refusePublicDeploy("0.0.0.0", auth, "")
	if err == nil {
		t.Fatal("a public bind with auth off started")
	}
	if !strings.Contains(err.Error(), "auth.enabled") {
		t.Fatalf("the refusal does not name auth.enabled: %v", err)
	}
}

func TestPublicBindRefusesEmptyRPID(t *testing.T) {
	auth := publicAuth()
	auth.RPID = ""
	err := refusePublicDeploy("192.0.2.10", auth, "")
	if err == nil {
		t.Fatal("a public bind with no rp_id started")
	}
	if !strings.Contains(err.Error(), "auth.rp_id") {
		t.Fatalf("the refusal does not name auth.rp_id: %v", err)
	}
}

// 「[Fable 5.2] A public deploy naming nobody, and no primary to hear the roots from, has」
// 「[Fable 5.2] nobody it could ever admit.」
func TestPublicBindRefusesEmptyRootIdentities(t *testing.T) {
	auth := publicAuth()
	auth.RootIdentities = nil
	err := refusePublicDeploy("0.0.0.0", auth, "")
	if err == nil {
		t.Fatal("a public bind naming no root identity started")
	}
	if !strings.Contains(err.Error(), "auth.root_identities") {
		t.Fatalf("the refusal does not name auth.root_identities: %v", err)
	}
}

// "laye decides who a person is, by one id"
// 「[Fable 5.2] k and l name no roots of their own: they hear them from q, where their people log in.」
func TestPublicBindWhosePeopleLogInAtThePrimaryNamesNoRoots(t *testing.T) {
	auth := publicAuth()
	auth.RootIdentities = nil
	if err := refusePublicDeploy("0.0.0.0", auth, "https://api.q.example"); err != nil {
		t.Fatalf("a node whose people log in at its primary was refused for naming no roots: %v", err)
	}
}

func TestPublicBindStartsWhenEverythingIsNamed(t *testing.T) {
	if err := refusePublicDeploy("0.0.0.0", publicAuth(), ""); err != nil {
		t.Fatalf("a fully configured public deploy was refused: %v", err)
	}
}

// The park's gate is reached over https while the kiosk behind it listens on
// loopback. The socket says plain http and the browser is on TLS.
func TestTLSIsReadFromTheOriginsNotTheSocket(t *testing.T) {
	tls, err := servedOverTLS([]string{"https://pond.example"})
	if err != nil {
		t.Fatal(err)
	}
	if !tls {
		t.Fatal("an https rp_origin did not count as TLS")
	}
	tls, err = servedOverTLS([]string{"http://localhost:8820", "http://127.0.0.1:8770"})
	if err != nil {
		t.Fatal(err)
	}
	if tls {
		t.Fatal("loopback http origins counted as TLS")
	}
	tls, err = servedOverTLS(nil)
	if err != nil {
		t.Fatal(err)
	}
	if tls {
		t.Fatal("an unset rp_origins counted as TLS")
	}
}

// A deployment serving both loses the cookie on its plain-http origin. Reading
// the list as http instead would drop Secure on the one that needs it.
func TestOneHTTPSOriginIsEnough(t *testing.T) {
	tls, err := servedOverTLS([]string{"http://localhost:8820", "https://pond.example"})
	if err != nil {
		t.Fatal(err)
	}
	if !tls {
		t.Fatal("a mixed rp_origins did not count as TLS")
	}
}

// An unparseable origin used to be skipped, and skipping the only https entry
// silently drops Secure from every auth cookie. Guessing either way is a lie,
// so a bad entry refuses instead.
func TestUnparseableOriginRefuses(t *testing.T) {
	if _, err := servedOverTLS([]string{"://tenniscourt"}); err == nil {
		t.Fatal("an unparseable origin was skipped instead of refused")
	}
	if _, err := servedOverTLS([]string{"://tenniscourt", "https://pond.example"}); err == nil {
		t.Fatal("an https origin excused the unparseable one before it")
	}
}

// "nil is nil"

// "absence is absence": a node whose am.toml left out what it runs with does
// not start, and the refusal names every key left out at once.
func TestWhatANodeRunsWithIsSaid(t *testing.T) {
	cfg := loadedFrom(t, "[auth]\nenabled = false\n")
	err := RefuseUnsaid(cfg)
	if err == nil {
		t.Fatal("a config that said only auth.enabled started a node")
	}
	for _, key := range []string{"server.port", "storage.backend", "server.rate_limit.auth_burst", "pulse.ticker_interval_seconds"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("the refusal does not name %s: %v", key, err)
		}
	}
	if strings.Contains(err.Error(), "auth.enabled") {
		t.Errorf("the refusal names auth.enabled, which was said: %v", err)
	}
}

// Whether a gate stands is said, true or false, and leaving it out does not
// open one.
func TestAGateLeftOutIsRefused(t *testing.T) {
	err := RefuseUnsaid(loadedFrom(t, ""))
	if err == nil || !strings.Contains(err.Error(), "auth.enabled") {
		t.Fatalf("a config that left auth.enabled out was not refused for it: %v", err)
	}
}

// A gate that stands asks how long its sessions last.
func TestAGateSaysHowLongASessionLasts(t *testing.T) {
	err := RefuseUnsaid(loadedFrom(t, "[auth]\nenabled = true\n"))
	if err == nil || !strings.Contains(err.Error(), "auth.session_expiry_hours") {
		t.Fatalf("a gate that stands was not asked for its session length: %v", err)
	}
}

// "let's say it becomes required to have a name, nameless cannot exist anymore once all nodes have a name"
// A QNTX started with no [node] name does not start (NODE_007).
func TestANodeWithNoNameDoesNotStart(t *testing.T) {
	example, err := os.ReadFile(filepath.Join("..", "am.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	named := string(example)
	nameless := strings.Replace(named, `name = "the-node"`, "", 1)
	if nameless == named {
		t.Fatal("am.example.toml no longer names its node as this test expects")
	}
	err = RefuseUnsaid(loadedFrom(t, nameless))
	if err == nil || !strings.Contains(err.Error(), "node.name") {
		t.Fatalf("a node with no name was not refused for it: %v", err)
	}
	empty := strings.Replace(named, `name = "the-node"`, `name = "  "`, 1)
	err = RefuseUnsaid(loadedFrom(t, empty))
	if err == nil || !strings.Contains(err.Error(), "node.name") {
		t.Fatalf("a node named nothing was not refused for it: %v", err)
	}
}

// The example am.toml is a node that starts: it says everything a node runs
// with, and what it says holds.
func TestTheExampleConfigStartsANode(t *testing.T) {
	example, err := os.ReadFile(filepath.Join("..", "am.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadedFrom(t, string(example))
	if err := cfg.Validate(); err != nil {
		t.Errorf("am.example.toml does not hold: %v", err)
	}
	if err := RefuseUnsaid(cfg); err != nil {
		t.Errorf("am.example.toml leaves out what a node runs with: %v", err)
	}
}

func loadedFrom(t *testing.T, amToml string) *appcfg.Config {
	t.Helper()
	v := viper.New()
	v.SetConfigType("toml")
	if err := v.ReadConfig(strings.NewReader(amToml)); err != nil {
		t.Fatalf("am.toml did not parse: %v", err)
	}
	cfg, err := appcfg.LoadWithViper(v)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The refusal names the address it read, so a deployment that is public by
// accident can see which address made it so.
func TestRefusalNamesTheBindAddress(t *testing.T) {
	auth := publicAuth()
	auth.RootIdentities = nil
	err := refusePublicDeploy("198.51.100.7", auth, "")
	if err == nil || !strings.Contains(err.Error(), "198.51.100.7") {
		t.Fatalf("the refusal does not name the bind address: %v", err)
	}
}
