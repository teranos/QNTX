// 「[Opus 5.6] Package usage is what the Usage element in QNTX-Web reads, and its presses.」
//
// "to me it seems like usage things should be in their own go subpackage, not all in server all the time"
package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/teranos/QNTX/ats"
	am "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.6] ReadingPredicate and ReadingActor are what ug writes a reading of Claude Code's week as.」
	ReadingPredicate = "rate_limit"
	ReadingActor     = "ug"
)

// 「[Opus 5.6] layer is this QNTX, as what makes the Errors a press is answered with.」
var layer = errors.From("qntx")

// 「[Opus 5.6] Node is what usage takes of the node it is in, and all of it.」
type Node struct {
	Context context.Context
	Logger  *zap.SugaredLogger
	DB      *sql.DB
	// 「[Opus 5.6] StoreFor is the store of the namespace the caller stands in.」
	StoreFor func(*http.Request) (ats.AttestationStore, error)
	// 「[Opus 5.6] GitHub is whom the ceilings ask; false is a node that does not sign as the GitHub App.」
	GitHub func() (Asker, bool)
	Sentry Sentry
	// 「[Opus 5.6] Google is what the node read of its costs there; nil is a node whose costs are not connected.」
	Google func() (*Google, error)
	// 「[Opus 5.6] GoogleRate keeps a max at Google.」
	GoogleRate SetsRate
	// 「[Opus 5.6] GoogleToken is the node let in at Google, and Tell is a mail from the node to ROOT.」
	GoogleToken func(ctx context.Context) (string, error)
	Tell        func(ctx context.Context, subject, said string) error
	// 「[Opus 5.6] Logins is each namespace's one-year login to Claude, as the element reads it.」
	Logins func(now time.Time) (any, error)
	// 「[Opus 5.6] IdentityToken is the node saying who it is to audience, and DID who that is.」
	IdentityToken func(audience string) (string, error)
	DID           func() string

	// 「[Opus 5.6] Method, Failed and Whole are how the node answers what it refuses and what went wrong.」
	Method func(w http.ResponseWriter, r *http.Request, method string) bool
	Failed func(w http.ResponseWriter, err error, context string, status int)
	Whole  func(w http.ResponseWriter, status int, failure errors.Error)
}

// 「[Opus 5.6] Sentry is what the node knows of what Sentry took.」
type Sentry interface {
	// 「[Opus 5.6] Capped is each project with a cap a day.」
	Capped() []string
	// 「[Opus 5.6] Period is the quota's period now is in.」
	Period(now time.Time) (from, to time.Time)
	Day(ctx context.Context, project string, now time.Time) (SentryDay, error)
	Hours(ctx context.Context, project string, now time.Time) ([usageHoursDrawn]int, error)
	// 「[Opus 5.6] All is one of the quotas of the organization, its errors or its spans: the one answer of it, which the」
	// 「[Opus 5.6] element and the widget both read.」
	All(ctx context.Context, of string, now time.Time) (SentryQuota, error)
	// 「[Opus 5.6] RaisedBy is what one press raises a project's day by.」
	RaisedBy() int
}

// 「[Opus 5.6] What All is asked of, as Sentry calls it.」
const (
	SentryErrors = "errors"
	SentrySpans  = "spans"
)

// 「[Opus 5.6] SentryQuota is what every project took of a quota in its period, and in the last 24 hours. Refused is that」
// 「[Opus 5.6] Sentry takes no more now, as Sentry says it. What was taken being past what the node holds it to is not that:」
// 「[Opus 5.6] on 2 January 2027 Sentry had taken 2962 errors of 2000, and was taking them still.」
type SentryQuota struct {
	Took    int  `json:"took"`
	Of      int  `json:"of"`
	PerDay  int  `json:"per_day"`
	Refused bool `json:"refused"`
}

// 「[Opus 5.6] SentryDay is one project's day.」
type SentryDay struct {
	Project   string `json:"project"`
	Took      int    `json:"took"`
	PerDay    int    `json:"per_day"`
	CountedBy string `json:"counted_by"`
	Paused    bool   `json:"paused"`
	Full      bool   `json:"full"`
	Cap       int    `json:"cap"`
}

// 「[Opus 5.6] Usage holds what was last read, between two readings.」
type Usage struct {
	node   Node
	ctx    context.Context
	logger *zap.SugaredLogger
	nodeDB *sql.DB

	bills  githubUsage
	before usageBefore

	cloudsMu sync.Mutex
	clouds   map[string]Cloud
	// 「[Opus 5.6] azureDays is what each day at Azure was charged, in dollars, and azurePaid what of it a credit paid.」
	azureDays, azurePaid map[time.Time]float64
	// 「[Fable 5.2] azurePriced is what Azure listed for a meter, and when it was asked.」
	azurePriced map[azureFreeOf]azurePriced
	// 「[Opus 5.6] awsAt is when AWS last counted what the budget says.」
	awsAt time.Time
	// 「[Opus 5.6] awsOf is the budget a month's max at AWS is set on.」
	awsOf am.UsageAWSConfig
	// 「[Fable 5.2] awsDays is what each day of this week cost at AWS, in dollars, as the bucket says.」
	awsDays map[time.Time]float64
	// 「[Fable 5.2] awsSet is that a max was set at AWS, and AWS did not say a cost since that is no lower than the one that stood.」
	awsSet bool

	// 「[Opus 5.6] cloudflare is what Cloudflare last said, behind cloudsMu too.」
	cloudflare *Cloudflare
	// 「[Opus 5.6] cloudflareToken is WatchCloudflare's alone.」
	cloudflareToken string

	// 「[Opus 5.6] widgetMu is held while a max is pressed on the widget, so that two presses are two steps.」
	widgetMu sync.Mutex

	netMu sync.Mutex
	// 「[Opus 5.6] netClosing is held while a project is closed or opened, so that a press and a reading do not cross.」
	netClosing sync.Mutex
	net        map[string]netRead
}

// 「[Opus 5.6] New is the usage of node.」
func New(node Node) *Usage {
	return &Usage{node: node, ctx: node.Context, logger: node.Logger, nodeDB: node.DB}
}

// 「[Opus 5.6] answer is what the element reads; a body that did not reach it is said in the log.」
func (s *Usage) answer(w http.ResponseWriter, said any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(said); err != nil {
		s.logger.Named("usage").Errorw("What the Usage element asked for did not reach it", "error", err)
	}
}
