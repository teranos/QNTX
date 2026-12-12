package claudeharness

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/claudecode"
)

// 「[Opus 5.5] A turn the plugin runs is run as core said it: a field of」
// 「[Opus 5.5] claudecode.Said that does not cross the wire runs the turn another way」
// 「[Opus 5.5] (Agents dropped ran an agent of the agents' herdr-core as root).」
func TestEveryFieldOfSaidCrossesToThePlugin(t *testing.T) {
	notCrossing := map[string]bool{"Binary": true, "Says": true, "Started": true}
	var sent claudecode.Said
	value := reflect.ValueOf(&sent).Elem()
	for i := 0; i < value.NumField(); i++ {
		name := value.Type().Field(i).Name
		if notCrossing[name] {
			continue
		}
		field := value.Field(i)
		switch field.Kind() {
		case reflect.String:
			field.SetString(name + "-sent")
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Slice:
			switch field.Type().Elem().Kind() {
			case reflect.String:
				field.Set(reflect.ValueOf([]string{name + "-sent"}))
			case reflect.Struct:
				field.Set(reflect.ValueOf([]claudecode.MCPServer{{Name: name + "-sent", URL: "http://127.0.0.1:1/mcp"}}))
			default:
				t.Fatalf("Said.%s is a %s this test does not fill", name, field.Type())
			}
		default:
			t.Fatalf("Said.%s is a %s this test does not fill", name, field.Type())
		}
	}

	wire, err := json.Marshal(RunOf(sent))
	require.NoError(t, err)
	var arrived Run
	require.NoError(t, json.Unmarshal(wire, &arrived))
	run := arrived.said("the-plugins-claude", "what is said", nil)

	ran := reflect.ValueOf(run)
	for i := 0; i < value.NumField(); i++ {
		name := value.Type().Field(i).Name
		if notCrossing[name] {
			continue
		}
		assert.Equal(t, value.Field(i).Interface(), ran.FieldByName(name).Interface(), "Said.%s did not cross to the plugin", name)
	}
}
