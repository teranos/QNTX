package config

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// "Everything that sends to sentry needs to come under centralised management"
// "Do it, take it all from am.toml"
// 「[Opus 5.5] A Sentry project is known to the node only as am.toml says it: [sentry] dsn and project for the」
// 「[Opus 5.5] node's own, and each line of [sentry.projects] for a source's. QNTX names none of its own.」

// 「[Opus 5.5] SentryPerDayDefault is the cap a day of a project am.toml names and [sentry.per_day] does not.」
const SentryPerDayDefault = 100

// 「[Opus 5.6] SentryPlanFree is the plan an organization at Sentry is on that pays for none.」
const SentryPlanFree = "Developer"

// 「[Opus 5.6] PlanNamed is the plan am.toml says, and the free one where it says none.」
func (c SentryConfig) PlanNamed() string {
	if c.Plan == "" {
		return SentryPlanFree
	}
	return c.Plan
}

// 「[Opus 5.5] SentryProject is one project am.toml sends errors to: Name as am.toml says it, ID the project the」
// 「[Opus 5.5] DSN ends in, which is what Sentry is asked by, and PerDay its cap a day.」
type SentryProject struct {
	Name   string
	ID     string
	PerDay int
}

// 「[Opus 5.5] SentryProjectID is the project a DSN sends to: the last part of its path.」
func SentryProjectID(dsn string) string {
	at, err := url.Parse(dsn)
	if err != nil {
		return ""
	}
	path := strings.TrimSuffix(at.Path, "/")
	return path[strings.LastIndex(path, "/")+1:]
}

// 「[Opus 5.5] nodeName is the name of the node's own project: [sentry] project where it says a slug, else the」
// 「[Opus 5.5] id its DSN ends in. No DSN, the node sends nothing and has none.」
func (c SentryConfig) nodeName() string {
	if c.DSN == "" {
		return ""
	}
	if _, err := strconv.ParseUint(c.Project, 10, 64); c.Project != "" && err != nil {
		return c.Project
	}
	return SentryProjectID(c.DSN)
}

// 「[Opus 5.5] ProjectOf is the name of the project source's errors go to: the node's own where [sentry.projects]」
// 「[Opus 5.5] gives it no DSN or the node's, else the first of the sources whose DSN ends in the same project,」
// 「[Opus 5.5] so laye and laye-app sent to one project are one project, laye.」
func (c SentryConfig) ProjectOf(source string) string {
	dsn := c.Projects[source]
	if dsn == "" {
		return c.nodeName()
	}
	id := SentryProjectID(dsn)
	if c.DSN != "" && id == SentryProjectID(c.DSN) {
		return c.nodeName()
	}
	name := source
	for other, said := range c.Projects {
		if other < name && SentryProjectID(said) == id {
			name = other
		}
	}
	return name
}

// 「[Opus 5.5] SentryProjects is every project am.toml sends errors to that has a cap a day, by name: each takes」
// 「[Opus 5.5] SentryPerDayDefault unless [sentry.per_day] says otherwise, and 0 there is no cap of its own.」
func (c SentryConfig) SentryProjects() []SentryProject {
	ids := map[string]string{}
	if name := c.nodeName(); name != "" {
		ids[name] = SentryProjectID(c.DSN)
	}
	for source, dsn := range c.Projects {
		if dsn != "" {
			ids[c.ProjectOf(source)] = SentryProjectID(dsn)
		}
	}
	projects := []SentryProject{}
	for name, id := range ids {
		most, said := c.PerDay[name]
		if !said {
			most = SentryPerDayDefault
		}
		if most > 0 {
			projects = append(projects, SentryProject{Name: name, ID: id, PerDay: most})
		}
	}
	slices.SortFunc(projects, func(a, b SentryProject) int { return strings.Compare(a.Name, b.Name) })
	return projects
}

// 「[Opus 5.5] SentryProjectNamed is the project am.toml names name, with its cap, and whether it has one.」
func (c SentryConfig) SentryProjectNamed(name string) (SentryProject, bool) {
	for _, project := range c.SentryProjects() {
		if project.Name == name {
			return project, true
		}
	}
	return SentryProject{}, false
}
