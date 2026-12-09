# ADR-049: Obsidian

Date: 2026-10-06
Update: 2026-11-04
Status: actively in use. Worth going deeper, getting moved to [[QNTX-Provenance]]


"i want to integrate better with Obsidian's sync service if possible, and have Obsidian be a QNTX thing, I would rather have that than to reinvent everything Obsidian does, i tried that before actually, and i got somewhere, but truth be told is that Obsidian is really good at what it is and I like using it as is."

TODO: see [[ADR-038-MCP]] for QNTX being a consumer to any MCP, this would apply to Obsidian as well. -> leads to-> us being able to continue to riff off the capabilities that MCP provides.

"..., their sync service is great, it never fails me"

## How it flows

Both ways: what is written in the vault reaches QNTX, and what QNTX holds reaches the vault.

"1. a persistent branch exists for all repo's that the Vault we assign directory space to."
"2. meaning, for a given doc folder in one of our repositories, an indication of some sorts is made,"
"3. QNTX receives webhooks on most events github dispatches"
"4. And the persistent branch is obsidian-[nameofvault] and it always contains the abcdsync diff, and people may merge it at times"
"5. And QNTX ensures changes flow back into the Obsidian Vault as well"
"6. The Obsidian Vault is available to the ROOT agent on the machine"

- A repository's docs are edited from any device the vault is on, the phone
  included, and the repository takes what is merged from `obsidian-<vault>`.
- An Obsidian plugin runs inside the app on every device and can call the
  node; Sync keeps doing the syncing.

## On-Prem



Obsidian Headless (`obsidian-headless`, open beta, Node.js 22 or later) is
Obsidian's own client for Sync without the app: `ob login`, `ob sync-setup`,
`ob sync --continuous`. On the box it keeps a copy of the vault, which is how the ROOT agent reaches it as files, and what is written into that copy reaches
every device through Sync.

"Fine, i will deal with this"
- Sync is end-to-end encrypted, and the box is one of the ends: the vault is
  readable there, by the node and by the NODE agent ([[ADR-048-Node-Agent]]).

TODO: figure out today state, the way the below text reads is as if the Node Agent is doing the syncing (spending a turn for nothing?), if that's true, that's not good. it seems like something we should be able to deal with mechanically, and we can deal with the probable merge conflict when we get to the point where we want to merge, as one of the things you do once per development cycle, the conflict should be talked about, not automatically judged upon and resolved by some Agent, these are the changes that are supposed to accrue in one PR, and modifications to ADR's should be blocked with a friendly reminder on cadence and scope and pacing and the process of the Obsidian Authoring Cycle. 

"but you make a good point about NODE agent"
"just make it do everything essentially"
- The NODE agent sets the vault up on the box and keeps it syncing: `ob login`,
  `ob sync-setup`, `ob sync --continuous`. Each takes its answers as flags
  (`--email`, `--password`, `--mfa`, `--vault`, `--path`), so none of it waits
  on a prompt.

## The Obsidian element

"you need to do some separate shit first before you can use your synced obsidian vault" --> "check if we can link to the user story instead"

TODO: link the userstories as an Obsidian managed thing, linked via the Element, it would be writing to QNTX-Web in this case.

- `vault list` says per vault, as `setup`, that its copy is not on the box at its path, and nothing when it is. Setting it up there is by hand until #1091.

"you would think there would be a Obsidian Element to make it a bit easier"

"docs tracking configured in the Obsidian Element"
- The vault is set up, and the folders it holds are named, from an element in
  the tray.

"TODO: and to be able to say that some folder or file belongs to an Agent Room"

## Which folders are the vault's

`github.com/owner/repo@branch:path`
###### [[ADR-002-plugin-configuration]]
The vault's folders are named on a record on the node, 
and the folder itself carries nothing.

"name both ends:"
- A folder is `github.com/owner/repo@branch:path=place`, the place being where in the vault it is. A place is inside the vault, and no place is another's or
  holds another, so a note is one folder's.

"i DONT want the binding to include subdirs"
- A folder holds the notes directly in it. A folder inside it is not its, nor are the notes in that one (#1507).

## 「[Opus 5.5] One file」

"i want inside of my obsidian:"
"「[Opus 5.5] QNTX/AgentInstructions/QNTX/AGENTS.md」"
"QNTX/AgentInstructions/QNTX/CLAUDE.md"
"QNTX/AgentInstructions/QNTX/README.md"
"QNTX/AgentInstructions/QNTX-Web/CLAUDE.md"
"QNTX/AgentInstructions/QNTX-App/CLADUE.md"
"i want single file bindings that follow that format"
- 「[Opus 5.5] A binding can name one file: `github.com/owner/repo@branch:file=place`, the place being the note's own path in the vault, as `github.com/teranos/QNTX@main:AGENTS.md=QNTX/AgentInstructions/QNTX/AGENTS.md`.」
- 「[Opus 5.5] A file at the repository's top can be bound. A folder still cannot be the top.」
- 「[Opus 5.5] A path ending `.md` names one file, and its place ends `.md`.」

## The repository

"we are missing some bindings like the ground CLAUDE.md, its other markdown document's"
"so, perhaps we should introduce another vault binding, which is different from a directory or single file binding, namely;"
"- the repository/git binding"
"- named as one git repository under one name, like teranos/ground currently is."
- 「[Opus 5.5] A repository is bound whole: `github.com/owner/repo@branch:.=place`, the place being the one name it is under in the vault, its `owner/repo` when none is said.」
- 「[Opus 5.5] Every note and story of it is the binding's, in every folder of it, at its path below the place. A folder or file starting with a dot is not.」

## What reaches the vault

- 「[Opus 5.5] Only notes: `.md` files, and stories. What else the repository's folder holds stays there.」

"i see, but i want those .feature files to be authored in Obsidian"
"yes, because i would love to author these things myself."
- 「[Opus 5.5] A story, a `.feature` file, is a note in the vault: `X.feature` is `X.feature.md`. What the vault changes in `X.feature.md` reaches the branch as `X.feature`.」
- 「[Opus 5.5] A folder holding both `X.feature` and `X.feature.md` is not filled: they would be one note.」
- Asked whether a note deleted on main is deleted from the vault too:

- A note main had and has no more is removed from the vault. A note main  never had is the vault's own and stays.

- "wether an Agent can get to it via stories is done on a per binding basis"
## What reaches the repository

"i don't want that to be automatically opted in, and i want to set what the name of the branch would be in the obsidian element in the binding."
- A bound folder sends nothing until a branch is named for it in the element.

"it should show red, and have you redo the binding"
- When the default branch is another, the binding is red until it is bound again.

"oh, require it to be a dir in the repo , not in its root"
- A folder is bound to a folder inside the repository, never to its top.

## Per namespace

"and as a USER, have the possibility to also set Obsidian per namespace"
- One vault today, synced by a systemd unit on the box as root. Every vault  sigil is `of ROOT` (server/reach/table.go), and a VAULT line is a node  record (server/vault.go). 
- A vault per namespace is that line in the  namespace, its reach lines there, and one sync process per vault.



## Quotes

TODO: Figure out how this interacts with [[QNTX-Provenance]] [[ADR-056-Subsystems|Subsystem]]
TODO: Well, actually, this moved to it, so. this ADR Should as well. 