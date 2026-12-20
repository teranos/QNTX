package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const sentryAt = "https://k@o1.ingest.de.sentry.io/"

// "Do it, take it all from am.toml"
// 「[Opus 5.5] Every project is as am.toml says it: the node's by project, the rest by the key that sends to it,」
// 「[Opus 5.5] sources sent to one project are one, named by the first, and Sentry is asked by the DSN's id.」
func TestEveryProjectIsAsAmTomlSaysIt(t *testing.T) {
	said := SentryConfig{
		DSN: sentryAt + "1", Project: "qntx-go",
		Projects: map[string]string{
			"laye": sentryAt + "2", "laye-app": sentryAt + "2", "c": sentryAt + "3", "own": sentryAt + "1",
		},
		PerDay: map[string]int{"c": 0, "laye": 40},
	}
	assert.Equal(t, "qntx-go", said.ProjectOf("anyone"), "a source am.toml gives no DSN is the node's")
	assert.Equal(t, "qntx-go", said.ProjectOf("own"), "a DSN of the node's own project is the node's")
	assert.Equal(t, "laye", said.ProjectOf("laye-app"))
	assert.Equal(t, "c", said.ProjectOf("c"))
	assert.Equal(t, []SentryProject{
		{Name: "laye", ID: "2", PerDay: 40},
		{Name: "qntx-go", ID: "1", PerDay: SentryPerDayDefault},
	}, said.SentryProjects(), "c is capped at 0: no cap of its own")
}

// 「[Opus 5.5] The node's project is named by the id its DSN ends in where project says an id or nothing, and a」
// 「[Opus 5.5] node with no DSN has none.」
func TestTheNodesProjectIsItsDSNsWhereNoSlugIsSaid(t *testing.T) {
	assert.Equal(t, "4511990416080976", SentryConfig{DSN: sentryAt + "4511990416080976", Project: "4511990416080976"}.ProjectOf("x"))
	assert.Equal(t, "7", SentryConfig{DSN: sentryAt + "7"}.ProjectOf("x"))
	assert.Empty(t, SentryConfig{}.SentryProjects())
	assert.Equal(t, "7", SentryProjectID("https://k@o1.ingest.de.sentry.io/7/"))
	assert.Equal(t, "1", SentryProjectID("https://clean@api.q.sbvh.nl/ix/sentry/1"))
}
