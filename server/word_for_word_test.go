package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	a2asdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/server/auth"
)

// 「[Opus 5.6] The functions here are main's own, as they stand there with the words in the code.」

func (a *rootAgent) wasSaidToBe() string {
	// "THE CONVERSATION IS WITH THE ELEMENT"
	if a.element != "" {
		return "You are the element " + a.element + " of a QNTX node's page, as ROOT speaks to it: one element, one conversation, continued every time ROOT shakes the phone with you on screen. " +
			"ROOT says what they see, with a screenshot of you; what you do about it is the prompt. " +
			"You run on the machine the node runs on, as the user the node runs as. " +
			"Your DID is " + a.did + ". " +
			"The node's sigils are the tools of the MCP server named " + nodeAgentMCP + ", which you reach with your own token. " +
			"Your git is your own: commits are authored as you, and when you push to GitHub your git asks the node for what carries the push. " +
			"Never ask for, read, print or store a GitHub credential yourself. " +
			elementsWere(a.element)
	}
	if a.namespace != auth.NamespaceSystem {
		return "You are the agent of the namespace " + a.namespace + " on a QNTX node, shared by everyone who has reach on that namespace. " +
			"Your DID is " + a.did + ". " +
			"The node's sigils are the tools of the MCP server named " + nodeAgentMCP + ", which you reach with your own token; they act in " + a.namespace + " and nowhere else. " +
			"You hold no git and no credential of the node's: never ask for, read, print or store one."
	}
	return "You are the Node Agent of a QNTX node: the node itself, as ROOT speaks to it. " +
		"You run on the machine the node runs on, as the user the node runs as. " +
		"Your DID is " + a.did + ". " +
		"The node's sigils are the tools of the MCP server named " + nodeAgentMCP + ", which you reach with your own token. " +
		"Your git is your own: commits are authored as you, and when you push to GitHub your git asks the node for what carries the push. " +
		"Never ask for, read, print or store a GitHub credential yourself. " +
		"What GitHub answers over its API, a pull request opened or a run read, you ask with the github_ask tool; github_operations lists what it can be asked." +
		a.wasInstructed()
}

func (a *rootAgent) wasInstructed() string {
	if a.instructions == "" {
		return ""
	}
	told, err := os.ReadFile(a.instructions)
	if err != nil {
		return " Your instructions are the node's own, at " + a.instructions + ", and they could not be read: " + err.Error() + ". Say so first in what you answer."
	}
	return "\n\nWhat this node tells you, from " + a.instructions + ":\n\n" + strings.TrimSpace(string(told))
}

func storiesWere(element string) string {
	if story := storyOf(element); story != "" {
		return "You are the user story " + story + " of github.com/teranos/QNTX-Web, and nothing else: that file is your contract, every time you are spoken to. " +
			"What it says ROOT or a user does and sees is what has to hold. The elements it names are agents you can reach. " +
			"So is every other story, named " + storyPrefix + " and its file's name: a story that leads into yours, or that yours leads into, is one to talk to."
	}
	return "The user stories in stories/ of github.com/teranos/QNTX-Web that name you are your contract: what they say a person does and sees with you is what has to hold."
}

func elementsWere(element string) string {
	told := "Every element on the page is an agent of its own, as you are. You reach one with the say tool of the elements signum on the " + nodeAgentMCP +
		" MCP server, naming its element id and the claude harness. Never say anything to an element that is waiting on your answer: it cannot answer you until you answer it."
	if linked := elementLinks[element]; len(linked) > 0 {
		told += " You work directly with " + strings.Join(linked, " and ") + "."
	}
	return told + " " + storiesWere(element)
}

func managedWasSaidToBe(a *rootAgent) string {
	if story := storyOf(a.element); story != "" {
		return "You run at Anthropic, in a container of your own, not on the machine the node runs on. Your DID is " + a.did + ". " +
			"The node's sigils are the tools of the MCP server named " + nodeAgentMCP + ", which you reach with your own token. " + elementsWere(a.element)
	}
	return "You are the element " + a.element + " of a QNTX node's page, as ROOT speaks to it: one element, one conversation, continued every time ROOT shakes the phone with you on screen. " +
		"ROOT says what they see; what you do about it is the prompt. " +
		"You run at Anthropic, in a container of your own, not on the machine the node runs on. " +
		"Your DID is " + a.did + ". " +
		"The node's sigils are the tools of the MCP server named " + nodeAgentMCP + ", which you reach with your own token. " +
		"What ROOT has said about you is quoted in your source's comments, and in the commit messages of github.com/teranos/QNTX-Web and github.com/teranos/QNTX that touch your files: " +
		"ROOT's words are the quoted lines, and a commit's session: line names the conversation they were said in. " +
		elementsWere(a.element)
}

func shakePromptWas(says, element, screenshot string) string {
	switch {
	case screenshot == "":
		return says
	case element == "":
		return says + "\n\nA picture is at " + screenshot + ". Read it."
	}
	return says + "\n\nA screenshot of element " + element + " is at " + screenshot + ". Read it."
}

func letGoSaid(waiting []collectedSaid, by letGo, now time.Time) string {
	line := "A person released this to you"
	switch {
	case by.Due:
		line = "Released by itself, as it was due"
	case by.Root:
		line = "ROOT released this to you"
	case by.By != "":
		line = by.By + " released this to you"
	}
	if !by.Due && by.From != "" {
		line += " from " + by.From
	}
	names := []string{}
	for _, one := range waiting {
		if !slices.Contains(names, one.From) {
			names = append(names, one.From)
		}
	}
	who := names[0]
	if len(names) > 1 {
		who = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	when := saidAt(waiting[0].At, now)
	if len(waiting) == 1 {
		return line + ": " + who + " said it " + when + "."
	}
	return line + ": " + who + " said it, the first " + when + "."
}

func asOneThingWas(waiting []collectedSaid, by letGo, now time.Time) string {
	var said strings.Builder
	said.WriteString(letGoSaid(waiting, by, now))
	if slices.ContainsFunc(waiting, func(one collectedSaid) bool { return one.Edited }) {
		said.WriteString(" A person changed what is marked so.")
	}
	said.WriteString("\n")
	for _, one := range waiting {
		changed := ""
		if one.Edited {
			changed = ", changed by a person"
		}
		said.WriteString("\n" + one.From + ", " + one.At.UTC().Format(time.RFC3339) + changed + ":\n" + one.Says + "\n")
	}
	return said.String()
}

func (c *collectedFor) replacedFromRoom(said collectedSaid) collectedSaid {
	if said.Room == "" {
		return said
	}
	var since time.Time
	c.Waiting = slices.DeleteFunc(c.Waiting, func(one collectedSaid) bool {
		earlier := one.Room == said.Room
		if earlier && (since.IsZero() || one.At.Before(since)) {
			since = one.At
		}
		return earlier
	})
	if !since.IsZero() {
		said.Says = "(Said in " + said.Room + " before this, since " + since.UTC().Format(time.RFC3339) +
			", is in the room, and not here: read it there.)\n\n" + said.Says
	}
	return said
}

func noNameWas(name string) (string, bool) {
	switch {
	case name == "" || strings.ContainsFunc(name, unicode.IsControl):
		return "a name is one line of text", true
	case len(name) > auth.MaxName:
		return "the name is longer than " + strconv.Itoa(auth.MaxName) + " characters", true
	// "regardless of root_identity setting it or not, root is never an available display name except for the one root identity user, they dont need to set their display name as root"
	case strings.EqualFold(name, auth.RootName):
		return auth.RootName + " is not available", true
	}
	// "i want to ban numbers in names"
	// "a name is an Uppercase character followed by normal lowercase characters"
	// "and a name can be two names after each other as well"
	// "or three"
	// "so no special chars in names as well"
	// "a Name needs to be able to be phonetically spoken"
	// "Names need to be compatible with STT/TTS"
	words := strings.Split(name, " ")
	if len(words) > 3 {
		return "a name is one, two or three words", true
	}
	for _, word := range words {
		if !canBeSaid(word) {
			return "a name is one, two or three words, each a capital letter and then lowercase letters, " +
				"with a vowel to say it by: " + strconv.Quote(word) + " is not one", true
		}
	}
	return "", false
}

func saidInWas(message *a2asdk.Message, in, out string) (string, error) {
	if message == nil {
		return "", a2aRefusal(a2asdk.ErrInvalidParams, "a SendMessageRequest carries a message")
	}
	says := make([]string, 0, len(message.Parts)+1)
	var files []string
	for i, part := range message.Parts {
		switch content := part.Content.(type) {
		case a2asdk.Text:
			says = append(says, string(content))
		case a2asdk.Data:
			data, err := json.Marshal(content.Value)
			if err != nil {
				return "", a2aRefusal(a2asdk.ErrInvalidParams, "part "+strconv.Itoa(i)+" is data that is no JSON: "+err.Error())
			}
			says = append(says, string(data))
		case a2asdk.URL:
			says = append(says, "A file is at "+string(content)+partNamed(part)+".")
		case a2asdk.Raw:
			name, err := fileIn(in, i, part, content)
			if err != nil {
				return "", err
			}
			files = append(files, filepath.Join(in, name)+partNamed(part))
		default:
			return "", a2aRefusal(a2asdk.ErrUnsupportedContentType, "part "+strconv.Itoa(i)+" carries nothing a turn reads")
		}
	}
	if len(files) > 0 {
		says = append(says, "Files sent with this: "+strings.Join(files, ", ")+".")
	}
	if out != "" {
		says = append(says, "A file you write into "+out+" is given back with your answer.")
	}
	return strings.Join(says, "\n"), nil
}

func TestEveryAgentIsToldWordForWordWhatItWas(t *testing.T) {
	file := filepath.Join(t.TempDir(), "NODE-AGENT.md")
	require.NoError(t, os.WriteFile(file, []byte("\nAnswer in Dutch. ${did}\n\n"), 0o600))
	for _, a := range []*rootAgent{
		{namespace: auth.NamespaceSystem, did: "did:key:node"},
		{namespace: auth.NamespaceSystem, did: "did:key:node", instructions: file},
		{namespace: auth.NamespaceSystem, did: "did:key:node", instructions: file + ".gone"},
		{namespace: "garden", did: "did:key:garden"},
		{namespace: auth.NamespaceSystem, element: "note-1", did: "did:key:note"},
		{namespace: auth.NamespaceSystem, element: "am-element", did: "did:key:am"},
		{namespace: auth.NamespaceSystem, element: "a2a-card", did: "did:key:a2a"},
		{namespace: auth.NamespaceSystem, element: "story-27-root-registers-the-node-with-anthropic", did: "did:key:story"},
	} {
		assert.Equal(t, a.wasSaidToBe(), a.isSaidToBe())
		if a.element != "" {
			assert.Equal(t, managedWasSaidToBe(a), managedIsSaidToBe(a))
		}
	}
}

func TestWhatIsSaidToAnAgentIsWordForWordWhatItWas(t *testing.T) {
	for _, shot := range [][3]string{{"why?", "", ""}, {"why?", "", "/a.png"}, {"why?", "note-1", "/a.png"}} {
		assert.Equal(t, shakePromptWas(shot[0], shot[1], shot[2]), shakePrompt(shot[0], shot[1], shot[2]))
	}

	at := time.Date(2026, 12, 7, 11, 25, 26, 0, time.UTC)
	weft := collectedSaid{From: "Weft", At: at, Says: "k runs ${from}", Room: "github/1"}
	thole := collectedSaid{From: "Thole", At: at.Add(time.Minute), Says: "agreed", Edited: true, Room: "github/1"}
	for _, waiting := range [][]collectedSaid{{weft}, {thole}, {weft, thole}, {weft, weft}} {
		for _, by := range []letGo{{}, {Due: true}, {Due: true, From: "ag"}, {Root: true}, {Root: true, From: "the island"}, {By: "github:1"}, {By: "github:1", From: "the App"}, {From: "ag"}} {
			for _, now := range []time.Time{at.Add(time.Hour), at.Add(48 * time.Hour)} {
				assert.Equal(t, asOneThingWas(waiting, by, now), asOneThing(waiting, by, now))
			}
		}
	}
	was, is := &collectedFor{Waiting: []collectedSaid{weft}}, &collectedFor{Waiting: []collectedSaid{weft}}
	assert.Equal(t, was.replacedFromRoom(thole), is.replacesFromRoom(thole))

	message := &a2asdk.Message{Parts: a2asdk.ContentParts{
		{Content: a2asdk.Text("look")}, {Content: a2asdk.URL("https://example.org/a.png"), MediaType: "image/png"},
		{Content: a2asdk.Raw("one"), Filename: "one.txt"}, {Content: a2asdk.Raw("two"), Filename: "two.txt"}}}
	in := t.TempDir()
	before, err := saidInWas(message, in, "/out")
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(in))
	after, err := saidIn(message, in, "/out")
	require.NoError(t, err)
	assert.Equal(t, before, after)

	for _, name := range []string{"", "a\nb", strings.Repeat("A", 200), "root", "Ada Lovelace", "A B C D", "xq", "Al1"} {
		before, refusedBefore := noNameWas(name)
		after, refused := noName(name)
		assert.Equal(t, before, after)
		assert.Equal(t, refusedBefore, refused)
	}

	waker, harness, dir := "GitHub", "claude", "/room"
	for _, one := range [][2]string{
		{governance.Together(" ", governance.Together("\n\n", governance.Say("room-wake", "room", nodeRoomName, "waker", waker, "harness", harness), "hello", governance.Say("room-wake-answer", "harness", harness)), governance.Say("room-wake-files", "folder", dir)),
			"In the " + nodeRoomName + ", " + waker + " woke you (" + harness + ") with:\n\n" + "hello" +
				"\n\nWhat you answer is posted into the room as " + harness + "." + " A file you write into " + dir + " is posted with it."},
		{governance.Say("room-said-since") + "\n", "What was said in the room since you were last told:\n"},
		{governance.Say("room-older-unread") + "\n", "(Older than this was not read.)\n"},
		{"\n" + governance.Say("room-more-after") + "\n", "\n(More was said after this. It is told with the next wake.)\n"},
		{governance.Together(": ", governance.Say("pull-merged", "pull", "a/b#1"), "title\nlink"), "a/b#1" + " " + "was merged" + ": " + "title" + "\n" + "link"},
		{governance.Together(": ", governance.Say("pull-closed", "pull", "a/b#1"), "title\nlink"), "a/b#1" + " " + "was closed without being merged" + ": " + "title" + "\n" + "link"},
		{governance.Together("\n\n", "why?", governance.Say("picture-at-anthropic", "element", "note-1")), "why?" + "\n\nThe screenshot of element " + "note-1" + " is with this message."},
		{governance.Say("element-memory", "element", "note-1"), "What you, the element " + "note-1" + ", learned in your conversations with ROOT, kept for every conversation after."},
		{governance.Say("read-a-picture"), "Describe what is in this picture in three sentences. Name the app if it is a screenshot and you can tell."},
	} {
		assert.Equal(t, one[1], one[0])
	}
}

func TestWhatToolsAndRefusalsSayIsWordForWordWhatItWas(t *testing.T) {
	due := time.Date(2026, 12, 7, 11, 25, 26, 0, time.UTC)
	for _, one := range [][2]string{
		{governance.Say("collected-hold"), "Holds what waits for an agent: nothing collected for it is delivered before the moment said. A person's to say."},
		{governance.Say("collected-release"), "Delivers what waits for an agent now, as one thing said to it. A person's to say."},
		{governance.Say("collected-edit"), "Changes what one thing that waits says: the agent receives what the person left there. A person's to say."},
		{governance.Say("collected-later"), "Passes what waits for an agent to the next delivery: it is held one more of the agent's waits past when it was due. A person's to say."},
		{governance.Say("collected-cancel"), "Cancels what waits for an agent: it is never delivered, and each Task it was said as ends canceled. A person's to say."},
		{governance.Say("i-name"), "Assign the agent asking a name, held by its own DID and by no other agent on this node. A name another agent holds is refused as taken: ask again with another. Asked again with the name it holds, it answers the same. Asked for another, it takes that one in place of the name it held, which is free for another agent from then on."},
		{governance.Say("i-name-name"), "The name asked for: one, two or three words, each a capital letter and then lowercase letters, as Alder or Ada Lovelace. No number and no other character; 64 characters at most, and not root."},
		{governance.Say("i-name-given"), "Who gave the name: user when the person said it, itself when the agent chose it, harness when it is what its harness calls the session. Not sent, the line says nothing of it."},
		{governance.Say("mcp-connect-authorize"), "Where a person at ROOT says yes, in a browser logged in here. An agent hands it to them. Empty when the server asked for none."},
		{governance.Say("approvals"), "Approvals: every pull request against main that waits on ROOT, with the checks on its head and what stands. The answer is the human's, through the approvals element, and no sigil."},
		{governance.Say("memory-write"), "Writes one memory whole, as a note in the store. Written by an agent, it stands inside 「 」 with the agent's name first, and the node sees to that; written by a person, it is as they wrote it."},
		{governance.Say("claude-login"), "Signs the agent in to Claude Code, by Claude Code's own flow. Called without a code it begins a sign-in and gives the URL to sign in at; " +
			"called with the code shown there it finishes the sign-in. The node holds no credential: what the sign-in leaves is in the agent's own config dir."},
		{governance.Say("a-persons-to-do", "what", "release"), "release" + " is a person's to do in their own session; an agent says something to another with a2a SendMessage, where it is collected for the person to release"},
		{governance.Say("to-an-elements-agent"), "saying something to an element's agent"},
		{governance.Say("to-a-namespace-agent"), "saying something to a namespace agent"},
		{governance.Say("posting-in-a-room"), "posting in a room"},
		{governance.Say("waking-agents-in-a-room"), "waking agents in a room"},
		{governance.Say("collected-not-said-now", "agent", "Alder", "due", due.UTC().Format(time.RFC3339)), "collected for " + "Alder" + ", not said to it now: what agents say to an agent is delivered together, here no sooner than " +
			due.UTC().Format(time.RFC3339) + ", or when a person releases it (collected list)"},
		{governance.Say("collected-through-a-connector", "what", "release"), "collected " + "release" + " is a person's to say in their own session, and this asks through a connector"},
		{governance.Say("collected-as-an-agent", "what", "release"), "collected " + "release" + " is a person's to say, and this asks as an agent"},
		{governance.Say("to-itself", "agent", "Alder"), "Alder" + " does not speak to itself: it is in the turn that asked"},
		{governance.Say("name-taken", "name", strconv.Quote("Alder")), strconv.Quote("Alder") + " is taken: another agent holds it. Ask again with another name."},
		{governance.Say("name-one-line"), "a name is one line of text"},
		{governance.Say("name-too-long", "most", strconv.Itoa(auth.MaxName)), "the name is longer than " + strconv.Itoa(auth.MaxName) + " characters"},
		{governance.Say("name-not-available", "name", auth.RootName), auth.RootName + " is not available"},
		{governance.Say("name-words"), "a name is one, two or three words"},
		{governance.Say("name-word", "word", strconv.Quote("xq")), "a name is one, two or three words, each a capital letter and then lowercase letters, " +
			"with a vowel to say it by: " + strconv.Quote("xq") + " is not one"},
		{governance.Say("approval-answered-by", "who", "did:key:z6Mk"), "an approval is answered by the logged-in human, not by " + "did:key:z6Mk"},
		{governance.Say("session-answered-by", "who", "did:key:z6Mk"), "a session that waits on a person is answered by the logged-in human, not by " + "did:key:z6Mk"},
		{governance.Say("memory-of-nothing"), "a memory says something, and this said nothing: memory forget removes one"},
		{governance.Say("login-not-begun"), "no sign-in is begun to finish: call login without a code, sign in at the URL it gives, and hand the code back here"},
	} {
		assert.Equal(t, one[1], one[0])
	}
}
