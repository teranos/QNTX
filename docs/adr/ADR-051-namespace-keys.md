# ADR-051: A namespace's keys

Date: 2026-10-08
Status: Unclear, in debate 

BRING YOUR OWN KEY
BYOK

USE INDUSTRY STANDARD LANGUAGE FOR THIS PLEASE, THIS IS NOT AN INVENTION, AND SHOULD NOT BE. GET RID OF THE VAGUENESS 

"customer, or friend who helps ne test in this casem provide their own key"

"User set's up other things that matter to them like sentry or they set the openrouter or anthropic api key."

"Handing the node their key: no place exists."

- am.toml takes `ssm://` and `env:` references and rejects a literal. Nothing
  lets a person type a key into the browser and have the node keep it.

"I want to get away from SSM actually"

"Node and Namespace configuration should be considered entirely different things"

- am.toml is the node's: written by the operator, read at start. A namespace's
  configuration is the namespace's own: its ns.toml, which holds its owner,
  whether it is enabled and when it was made ([ADR-026](ADR-026-Namespaces.md)), and what its people set
  at runtime. Its keys are part of that. Nothing of it touches am.toml, SSM, or
  the operator.

## The key

- A key is a line in the namespace: subject KEY, predicate the key's name,
  actor the owner, the value sealed in an attribute. Newest line per name
  holds, and a dropped key is a line that says so.
- Sealed with AES-256-GCM under a key derived from the node's own for that
  namespace, the way the ROOT agent's token is derived (internal/access).
- No sigil answers a value. The sigils list names, set a name to a value, and
  drop a name. Their reach line names no TOKEN, and the handler refuses a token
  or a connector at any level: a model never lists, sets or reads a key.
- Who sets them: ROOT, SUPER, and the namespace's owner as ns.toml names them.
  Who holds REACH on a namespace is unbuilt ([ADR-026](ADR-026-Namespaces.md)), and the owner is the one
  person a namespace names.
- A value leaves the node two ways: into the environment of the harness process
  the node starts for that namespace, the way the ROOT agent's plan token does
  (internal/claudecode/run.go), and to the provider a key is named after, which
  keys set and keys list ask whether it accepts the key (server/provider_keys.go).
  [ADR-048](ADR-048-Node-Agent.md) lays the rule for git, and it holds here: handed to the process,
  offered to no model.
- A namespace's agent in Pi is handed the key named for the provider its
  AGENT line names, as `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` or
  `OPENROUTER_API_KEY` ([ADR-053](ADR-053-Namespace-Agents.md)).

## Through the loss of the box

Asked whether a customer's key survives the loss of the box, given that the
sealed rows then go to the bucket with the attestations, under a key derived
from the node's, which itself sits in that bucket, so reading the bucket is
reading every key:

"Yes"

- A key is an attestation, so it rides the namespace's send to the bucket and
  its take-in after a rebuild ([ADR-037](ADR-037-operational-db.md)). The node's private key is kept at the
  parquet location by the Rust identity store, so the bucket is the boundary.

## The element

- Opened from ⍟, for the namespace the person stands in: the names, who set
  each and when, a field for a name and one for a value, save, drop. A value is
  never shown again.

## Claude is a sign-in

"there is no need to make someone mint an api key for claude"

- 「[Opus 5.6] A claude login sigil runs the sign-in, hands the URL out, takes the code in,」
  「[Opus 5.6] and claude am says whether the agent is signed in.」

「[Opus 5.6] The login could belong to the namespace」

"it should, this is the idea"

"people have better things to do with their lives than to have to keep logging in"

- 「[Opus 5.6] A namespace is signed in to Claude Code once, and its agent has that sign-in」
  「[Opus 5.6] whichever model it is.」

「[Opus 5.6] Do you want me to build that next, so a namespace logs in once a year instead of once a month?」

"yes"

- 「[Opus 5.6] The sign-in ends in Claude Code's one-year token, kept as the namespace's key」
  「[Opus 5.6] `claude`. Nobody types or sees it: the node reads it off Claude Code and seals it.」
  「[Opus 5.6] Dropping the key signs the namespace out. A sign-in the Console pays for is kept」
  「[Opus 5.6] as Claude Code keeps it, and drops the token held before it.」

## Not done

- The element.
- REACH on a namespace, which would widen who sets them past the owner.
