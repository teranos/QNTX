package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writingDoors is every way to be handed a store you can write, and each is a
// different promise about what stands behind the write.
//
// Read is not here. A caller holding what Read hands back cannot write at all,
// which is why the node's own lookups take it: they are outside this question
// by type rather than by inspection.
var writingDoors = map[string]bool{
	"Write":                         true, // an admission decides, and system needs MaySeeSystem
	"Universe":                      true, // the same guard as Write, for the rest of what a namespace holds
	"WriteAsPublic":                 true, // no admission at all, and never system or default
	"WriteWhatTheNodeKnowsOfItself": true, // a line about the node; the handler settled who may
	"TheNodesOwnRecords":            true, // the auth ceremony, which cannot ask for an admission
}

// storeWriters is every function in this package that asks for a store it can
// write, and what stands behind the write.
//
// server/namespaces holds the stores and hands them out at three doors, so the
// namespace a write lands in is no longer a handler's to decide. What is still
// worth writing down is which handlers write at all: a new one fails this test
// until somebody says what is behind it (ADR-027).
var storeWriters = map[string]string{
	"universeFor": "the admission path, and the only one: storeFor is this and then " +
		"its attestations, and a socket holds what it was admitted as and asks here. " +
		"It hands its caller's own namespace to Universe, which refuses system " +
		"without MaySeeSystem",
	"footing": "writes nothing. A step is asked at the door the stepper's writes will " +
		"go through, so the rectangle cannot land where universeFor would refuse: " +
		"a namespace switched off, or system without MaySeeSystem",

	"storeForWrite": "createAttestation's store: roles land in system whatever namespace the writer is in, " +
		"and who may write one is settled by mayGrantEvery and MayGrantRoles first",
	"writeReachLine": "a reach line lands in system, as createAttestation writes one, " +
		"and only after MayGrantRoles says ROOT, from /api/reach, which the reach table gives to ROOT",
	"writeStaandDef": "a stand's definition is trusted config, not an arrival: it lands in " +
		"system from /api/staands, which the reach table gives to ROOT and SUPER",
	"HandleStaand": "the one ANYONE route that writes: WriteAsPublic refuses system " +
		"and default before a store exists to write to",

	"mailRecords": "the mail the node sent on a plugin's behalf and the templates it fills. " +
		"A mail names a User, and no User is visible below SUPER, so it lands with what the " +
		"node knows of itself. Only a plugin holding the node's service token reaches the " +
		"writer, and ROOT alone governs what plugins call (ADR-041)",

	"pluginLine": "the plugins this node runs, what the node knows of itself. Reached " +
		"from the plugins sigils and the plugin config route, which the reach table gives to ROOT",

	"nodeRecord": "the node's GitHub settings (ADR-043), what the node knows of itself. " +
		"Reached from the github sigils, which the reach table gives to ROOT",

	// 「[Fable 5.2] A file the node keeps (ADR-058).」
	"attestHeld": "that this node holds a file it keeps (ADR-058), what the node knows of itself: " +
		"the asset, by the name its bytes have, held of the node's own DID by who brought it. " +
		"Reached from /api/files, which the reach table gives to ROOT",

	// "it is always attest, regardless of the asset supplying its own metadata"
	"attestEXIF": "the EXIF an asset this node holds carries (ADR-058), what the node knows of itself: " +
		"the asset, by the name its bytes have, with every EXIF tag read from those bytes, of and by the node's own DID. " +
		"Written when a file is kept, from /api/files and the plugins' file service, and by the node's own pass " +
		"over what it already holds; reached by no other route",

	// "listen, if there's screenshot and photograph, there is also video, and other things,"
	"attestQuickTime": "the QuickTime metadata keys a video this node holds carries (ADR-058), what the node knows of itself: " +
		"the asset, by the name its bytes have, with every key read from the file, of and by the node's own DID. " +
		"Written when a video is kept, from /api/files and the plugins' file service; reached by no other route",

	// 「[Fable 5.2] A file this node brought to the peer that is to hold it.」
	"attestBrought": "that a peer holds the bytes this node brought it, what the node knows of itself: " +
		"the asset, brought to the peer by the name the primary calls it, by this node. " +
		"Written by the node's own carrier and reached by no route",

	// 「[Opus 5.5] What a provider read in a picture this node holds.」
	"attestRead": "what the provider files.read_with names read in a picture this node holds, what the node knows of itself: " +
		"the asset, read in the words of that provider and its model, by this node. " +
		"Written by the nightly reading on a Pulse schedule and reached by no route",

	// 「[Opus 5.5] A copy this node let go of, because the peer holds the same bytes.」
	"attestLetGo": "that this node removed its own copy of a file the peer holds, what the node knows of itself: " +
		"the asset, let go of towards the peer by the name the primary calls it, by this node. " +
		"Written by the node's own carrier when files.let_go_once_brought is set, and reached by no route",

	"keepNameLine": "the name an agent gave itself (i name), in system through WriteWhatTheNodeKnowsOfItself: " +
		"a name is one agent's on the whole node, and an agent acting in one namespace does not see system. " +
		"Reached from i name, which the reach table gives to ROOT, SUPER and TOKEN, after itsOwnDID says the " +
		"caller is a token asking as itself and iName says no other DID holds the name; the line's subject and " +
		"actor are that DID and its predicate is agent:named, whatever was sent; and, before it, the line a revoked " +
		"token's name is let go of in, agent:unnamed, about the DID that held the name by the agent asking for it",

	"sessionStoreOf": "where an agent's session lands (ADR-048): the Node Agent's in system, which is " +
		"the node's own record whoever spoke to it, reached from the claude and pi sigils, which the " +
		"reach table gives to ROOT; a namespace agent's in its namespace, through Write as the caller " +
		"is admitted to act there, reached from the agents sigils, which the table gives to whoever acts " +
		"in a namespace and the handler narrows to the namespace named",
	"followLeftTurns": "the rest of a Node Agent turn the node's last process left running (ADR-048: the " +
		"node hosts the process, it starts it, resumes it and stops it), in system as sessionStoreOf " +
		"writes the Node Agent's: reached from nothing anyone calls, only from the node's own boot",
	"setAgentLine": "the AGENT line a namespace opts into its agent by (ADR-048), in the namespace's own " +
		"store through Write as the setter is admitted, after maySetAgent says they own the namespace, " +
		"or are ROOT or SUPER",
	"keepAnthropicLine": "the node's ANTHROPIC line, the ids of the rule its identity token is traded at, " +
		"and what ROOT's agents spend first and the cap on a Session at Anthropic, in system through WriteWhatTheNodeKnowsOfItself: a line about " +
		"the node, and the reach table names /api/anthropic, /api/anthropic/order and /api/anthropic/cap of ROOT alone",
	"keepGoogleCostLine": "the node's GOOGLE-COSTS, GOOGLE-BUDGET, GOOGLE-LIMIT, GOOGLE-DAY-LIMIT, GOOGLE-AGY and GOOGLE-SPEND lines, in system through " +
		"WriteWhatTheNodeKnowsOfItself: ROOT's yes at Google or ROOT's limit, and what Google's budgets reported to the node",
	"keepGoogleLine": "the node's GOOGLE line, what it was set up as at Google Cloud, in system through " +
		"WriteWhatTheNodeKnowsOfItself: a line about the node. Reached from the Google ceremony's callback, " +
		"an /auth/… route anyone reaches, only once Google named the account that said yes and h.IsRoot " +
		"says it is ROOT's: \"Given that I am ROOT and my google identity is the ROOT identity\"",
	// 「[Opus 5.6] A sign-in is asked for its store before the token is made.」
	"agentsLogin": "writes nothing. Claude Code prints the token of a sign-in once, so the store setKeyLine " +
		"will write it in is asked for before the sign-in begins, after mayHandle says they own the namespace, " +
		"or are ROOT or SUPER",
	"setKeyLine": "a KEY line of a namespace (ADR-051), in the namespace's own store through Write as " +
		"the setter is admitted, after keysAsking refuses a token or a connector and mayHandleKeys says " +
		"they own the namespace, or are ROOT or SUPER; and the key claude, which nobody hands over: the node " +
		"reads it off Claude Code at the end of agents login, which the reach table gives to no token, after " +
		"mayHandle says the same of whoever signs in, a connector they signed in to included",
	// 「[Opus 5.5] An MCP server the node consumes (ADR-038).」
	"writeConsumedLine": "an MCP or MCP_CALL line of the node, in system through Write as the caller is admitted, " +
		"after consumedUsing says they stand at ROOT, the node's agents included; a refreshed token is kept as " +
		"whoever's call refreshed it",

	"systemTasks": "a Task of the Node Agent or of an element's agent (A2A §3.4.2) lands in system, where " +
		"their sessions are written, what the node knows of itself. Reached from the Task operations at no tenant " +
		"and at element:<element>, which '/a2a/' gives to ROOT alone (\"ROOT can do anything\"), after the " +
		"lines say the sender reaches the agent's say over A2A",
	"namespaceTaskAgent": "a Task of a namespace's agent lands in the namespace, where its session is written, " +
		"through Write as the caller is admitted to act there. Reached from the Task operations at the " +
		"namespace's tenant, which '/a2a/' gives to ROOT alone, after the lines say the sender reaches agents say over A2A",

	"keepPasskeysOnce": "each record laye keeps of a person's passkey under /passkeys/ in the etcd am.toml names, " +
		"in system through WriteWhatTheNodeKnowsOfItself, as the node: \"QNTX can be the thing that holds stuff durably\". " +
		"Reached from nothing anyone calls, only from the node's own loop",

	"systemAttestor": "what the node writes about itself at the door. The /auth/… routes " +
		"are ANYONE because logging in cannot ask you to be logged in, so no admission " +
		"stands behind this one. The closed predicate vocabulary in server/auth does",
}

// A write reaching a namespace nothing decided it may have is what ADR-027 is
// about, so what writes is a list somebody wrote rather than whatever the
// package grew.
func TestEveryStoreWriterSaysWhy(t *testing.T) {
	found, err := writersInPackage(".")
	require.NoError(t, err)

	var named []string
	for name := range storeWriters {
		named = append(named, name)
	}
	sort.Strings(named)
	sort.Strings(found)

	assert.Equal(t, named, found,
		"a function asks to be handed a store it can write and ADR-027 has no line for it; "+
			"say what stands behind the write in storeWriters, or ask at held.Read instead")
}

// writersInPackage is every function in the package at dir that calls one of
// the writing doors on held. Test files are left out: a test naming a
// namespace is the test's own business and grants nothing at runtime.
func writersInPackage(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	var writers []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !asksToWrite(fn.Body) {
				continue
			}
			writers = append(writers, fn.Name.Name)
		}
	}
	return writers, nil
}

// asksToWrite reports whether a body calls a writing door on held. The
// receiver is checked as well as the name: Write is what a great many things
// are called, and only one of them hands out a namespace.
func asksToWrite(body *ast.BlockStmt) bool {
	asks := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		door, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !writingDoors[door.Sel.Name] {
			return true
		}
		if on, ok := door.X.(*ast.SelectorExpr); ok && on.Sel.Name == "held" {
			asks = true
			return false
		}
		return true
	})
	return asks
}

// nodeReaders is every function in this package that reaches for what the node
// knows about itself, and why that is the node's rather than a namespace's.
//
// "A namespace is its own universe inside of QNTX." What a namespace is made of
// is on namespaces.Made, and a backend answers for every field of it. What is
// left on the node is what the node has one of however many namespaces it runs,
// and saying which is what this list is for.
//
// A function that reaches nodeDB and is not written down here fails the test
// below. That is the whole of how this stays true when something new is added:
// it is a claim somebody makes in the open, or it is a thing a namespace has.
var nodeReaders = map[string]string{
	"handlers.go:health":                      "the health of the file underneath, which is the node's to answer",
	"github_forward.go:forwarder":             "the deliveries this node hands to the nodes it forwards to, kept in the node's own file until they are delivered",
	"errors_kept.go:keepErrors":               "every Error the node answered with, counted and kept every minute: the node's own record of its errors",
	"errors_kept.go:flushErrors":              "the errors the node answered with, kept as it stops",
	"errors_kept.go:writeErrorsOnce":          "one write of the errors the node answered with, and the rows that have gone",
	"errors_kept.go:HandleErrors":             "the node's own errors, read and emptied by ROOT",
	"errors_kept.go:listErrors":               "the node's own errors, as they are read",
	"errors_kept.go:deleteErrors":             "the node's own errors, taken away",
	"errors_passed_on.go:errorsWaiting":       "the node's own errors that wait to be passed on to the node that keeps them",
	"errors_passed_on.go:keepBegun":           "what each of the node's own errors goes as, kept before it goes",
	"errors_passed_on.go:passOn":              "which of the node's own errors the node that keeps them took",
	"errors_passed_on.go:takePassedOn":        "the errors other nodes passed on to this one, which keeps them",
	"errors_passed_on.go:forgetTakenIn":       "the ids of what other nodes passed on, taken away with their time",
	"keeps.go:keeps":                          "whether this node has a database of its own to keep every node's errors in",
	"spans_kept.go:keepSpansKept":             "every span the node ended, kept every minute: the node's own record of its spans",
	"spans_kept.go:flushSpans":                "the spans the node ended, kept as it stops",
	"spans_kept.go:spansIn":                   "where the spans the node ended are written while they have no file of their own",
	"spans_kept.go:spansStand":                "the spans the node ended before they had a file of their own, until their time is over",
	"spans_kept.go:HandleSpans":               "the node's own spans, read and emptied by ROOT",
	"errors_shown.go:idsToPass":               "the ids the node's own errors were shown under, for the node that keeps them",
	"errors_shown.go:readShown":               "the error a person was shown under an id, found in what the node keeps",
	"errors_sentry.go:ladder":                 "where the month stands with Sentry: what was sent and offered",
	"errors_sentry.go:offerToSentry":          "what of the node's errors is offered to Sentry, and what was sent",
	"errors_sentry_day.go:nodeSentToday":      "what the node sent each Sentry project today, counted against its cap",
	"errors_sentry_day.go:perDayOf":           "how much ROOT raised a Sentry project's cap today",
	"errors_sentry_day.go:raiseDay":           "ROOT's +10 of a Sentry project's day, and the node's held back errors it sends",
	"errors_sentry_day.go:projectSaid":        "what ROOT said of a Sentry project in the element: its cap a day, and whether it is paused",
	"errors_sentry_day.go:sayOfProject":       "ROOT's pause, resume or cap a day of a Sentry project, kept on the node",
	"phones_insights.go:alerted":              "which of the node's own errors the island alerted of, and when",
	"phones_insights.go:latestErrors":         "the node's own latest errors, shown on the island while Sentry refuses them",
	"phones_sentry.go:sentryStandingNow":      "the month's shade with Sentry, which the island stands for",
	"sentry_refusal_kept.go:askSentry":        "the latest error the node kept, which Sentry is asked with, counted against the month",
	"issues_kept.go:flushIssues":              "what the node logged, kept as it stops: one process's errors, not a namespace's",
	"issues_kept.go:keepIssues":               "what the node logged, kept every minute: one process's errors, not a namespace's",
	"issues_kept.go:seedIssues":               "today's issues as the node kept them, read back after a restart",
	"issues_kept.go:writeIssuesOnce":          "one write of what the node logged to issues_seen",
	"operational_watchdog.go:askTheStore":     "the same question on a tick, so a node that has stopped answering says so",
	"operational_watchdog.go:watchConnection": "the connection that question is asked on, held by nothing else",
	"operational_watchdog.go:operationalPool": "where the connections to the node's own file are while a ping waits on it",
	"lifecycle.go:Stop":                       "shutdown compares the pulse read connection with the node's own",
	"rooms_github.go:keepRoomComment":         "the comments waiting to be said into the Node Room, kept in the node's own file until the Room has them",
	"rooms_github.go:sayWaitingRoomComments":  "the sweep that says those waiting comments into the Node Room, from the node's own file",
	"sub_auth.go:Init":                        "the doors, which are the node's edge: am.toml says which namespace is behind each",
	"sub_config_watcher.go:Init":              "am.toml is the node's configuration, and watching it is the node's",
	"sub_nodedid.go:Init":                     "the node's own identity, the row keyed self",
	"sub_plugins.go:Init":                     "the plugin service registry, and plugins are the node's",
	"sub_plugins.go:keepsErrorsAt":            "whether the node keeps errors, so a plugin is handed the node as its DSN",
	"sub_ticker.go:openPulseReadDB":           "a second connection to the same file, so a read does not wait on a write",
	"usage.go:theUsage":                       "the node's database, handed to server/usage, whose own readers are below",
	"usage/usage.go:HandleLimit":              "the ceiling a week of every repository GitHub bills, as ROOT said it",
	"usage/usage.go:giveRepo":                 "ROOT's +$0.50 of one repository this week, and that it is no longer paused",
	"usage/usage.go:keepRepoPress":            "ROOT's Pause and own ceiling of one repository, kept on the node that holds it",
	"usage/usage.go:usageJobsInto":            "the jobs GitHub billed, which the App's one webhook brought this node",
	"usage/cloudflare.go:tellOfCloudflare":    "what ROOT was mailed of a limit at Cloudflare, so it is mailed once a day",
	"usage/net.go:keepNetPress":               "ROOT's +10 MB and own amount a day of one project's egress",
	"usage/net.go:netNow":                     "what ROOT said a project may send a day",
	"usage/net.go:tellOfNet":                  "what ROOT was mailed of a project's egress, so it is mailed once",
	"usage/rate_said.go:rateSaid":             "the most ROOT said a cloud may cost a day, a week and a month",
	"usage/rate_said.go:sayRate":              "a max of what a cloud may cost, as ROOT pressed it",
	"usage/usage.go:usagePaused":              "which repositories ROOT paused this week",
	"usage/github.go:ceilings":                "the ceiling a week of every repository GitHub bills, and of one its own",
	"usage/github.go:forgetHits":              "the repositories no longer stopped, taken off the node's list",
	"usage/github.go:holdRepo":                "a repository stopped, and each workflow the node switches off for it",
	"usage/github.go:keepJob":                 "a job GitHub billed, kept as the App's webhook brings it to the node",
	"usage/github.go:letRepoGo":               "each workflow the node switched off, forgotten as it is switched on again",
	"usage/github.go:readUsage":               "the jobs GitHub billed that are past their keep, taken away",
	"usage/github.go:usageGitHub":             "whether the node has a database of its own to keep a ceiling in",
	"usage/github.go:usageGivenTo":            "what ROOT gave each repository on top this week",
	"usage/github.go:usageHeldNow":            "each workflow the node switched off, and no other, to be switched on again",
	"wake_github.go:dueWakes":                 "the wakes waiting for a quiet room, kept in the node's own file so a restart does not lose them",
	"wake_github.go:tellDueAgents":            "the sweep that tells each agent whose room has gone quiet, from the node's own file",
	"wake_github.go:notRunByAnAgent":          "whether an agent ran a pull request, kept in the node's own file beside the comments said into the room",
	"wake_github.go:tellAgentTheRoom":         "what an agent was last told in a room, kept in the node's own file beside the comments waiting to be said into it",
}

// A namespace is made of what Made says, and what is left on the node is the
// node's. Which functions reach for the node's own database is a list somebody
// wrote rather than whatever the package grew.
func TestEveryNodeReaderSaysWhy(t *testing.T) {
	found, err := nodeReadersInPackage(".")
	require.NoError(t, err)
	// "to me it seems like usage things should be in their own go subpackage, not all in server all the time"
	inUsage, err := nodeReadersInPackage("usage")
	require.NoError(t, err)
	for _, one := range inUsage {
		found = append(found, "usage/"+one)
	}

	var named []string
	for name := range nodeReaders {
		named = append(named, name)
	}
	sort.Strings(named)
	sort.Strings(found)

	assert.Equal(t, named, found,
		"a function reaches what the node knows about itself and nothing says why it is the node's; "+
			"say so in nodeReaders, or take it from the namespace it belongs to")
}

// nodeReadersInPackage is every function in the package at dir that names
// nodeDB. Test files are left out: a test naming the node's database is the
// test's own business.
func nodeReadersInPackage(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	seen := map[string]bool{}
	var readers []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !namesTheNodesOwn(fn.Body) {
				continue
			}
			// Keyed by file as well as name: several subsystems are called
			// Init, and a new one must say why for itself rather than stand
			// behind another's line.
			where := name + ":" + fn.Name.Name
			if seen[where] {
				continue
			}
			seen[where] = true
			readers = append(readers, where)
		}
	}
	return readers, nil
}

// namesTheNodesOwn reports whether a body names nodeDB on anything.
func namesTheNodesOwn(body *ast.BlockStmt) bool {
	names := false
	ast.Inspect(body, func(n ast.Node) bool {
		field, ok := n.(*ast.SelectorExpr)
		if ok && field.Sel.Name == "nodeDB" {
			names = true
			return false
		}
		return true
	})
	return names
}
