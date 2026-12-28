package usage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func pressRate(s *Usage, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.HandleRate(w, httptest.NewRequest(http.MethodPost, RatePath, strings.NewReader(body)))
	return w
}

// "max rate: X day | Y week | Z month"
func TestAMaxIsSaidToTheCloudItIsOf(t *testing.T) {
	var kept []string
	s := onANode(t, func(node *Node) {
		node.GoogleRate = func(_ context.Context, project, per string, amount float64) (string, error) {
			if project == "shed" {
				return "nothing counts it", nil
			}
			kept = append(kept, fmt.Sprintf("%q %s %.2f", project, per, amount))
			return "", nil
		}
	})
	assert.Equal(t, http.StatusOK, pressRate(s, `{"cloud":"Google","project":"garden","per":"week","amount":7}`).Code)
	assert.Equal(t, http.StatusOK, pressRate(s, `{"cloud":"Google","project":"","per":"month","amount":0}`).Code)
	assert.Equal(t, []string{`"garden" week 7.00`, `"" month 0.00`}, kept)

	refused := pressRate(s, `{"cloud":"Google","project":"shed","per":"day","amount":1}`)
	assert.Equal(t, http.StatusBadRequest, refused.Code)
	assert.Contains(t, refused.Body.String(), "nothing counts it")
}

func TestAPressThatIsNoMaxIsRefused(t *testing.T) {
	s := onANode(t, nil)
	for _, body := range []string{``, `{"cloud":"Google","per":"year","amount":1}`, `{"cloud":"Google","per":"day"}`, `{"cloud":"Google","per":"day","amount":-1}`,
		`{"cloud":"Google","per":"day","amount":1}`, `{"cloud":"nowhere","per":"day","amount":1}`} {
		assert.Equal(t, http.StatusBadRequest, pressRate(s, body).Code, body)
	}
}

func TestEachMaxBeginsAgainByItself(t *testing.T) {
	now := at("2026-11-22T13:00:00Z")
	assert.Equal(t, []string{"2026-11-22", "2026-11-16", "2026-11-01"},
		[]string{Began(Day, now).Format("2006-01-02"), Began(Week, now).Format("2006-01-02"), Began(Month, now).Format("2006-01-02")})
}
