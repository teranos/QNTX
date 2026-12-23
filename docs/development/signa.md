# Signa

TODO: kill or convert 


Every signum the node holds or will hold, a table each, a row per sigil [ADR-039-Sigils](../adr/ADR-039-Sigils.md) . 
The mark says whether the sigil is real: `done` is served from its sigil over every surface it names, empty is not yet, `wont` is decided against. 
Every sigil is asked by subsystems too, over the subsystem surface (`Host.Ask`). 

- server/mcp.go offers every served route no sigil answers as an `http_<path>`
  tool that takes a method, a path, a query and a body, and says nothing of what the route takes or answers. A ROOT connector is shown 57 of them:
  embeddings 13, canvas 11, pulse 5, auth tokens and users 4, watchers 3, and attestations, files, types, prose, prompt, python execute, semantic search,
  element config, plugin config and logs, openrouter proxy, am statusline, i
  picture, a2a, debug, dev, crash test.
- server/a2a_card.go builds a card's skills from signa alone, so none of these is reached over A2A until it is a sigil.
## staands

TODO: rename to datapixel, spin off into it’s own repo

| sigil | mark |
| --- | --- |
| list | done |
| create | done |
| take-down | done |
| metrics | done |
| activity | done |
| visits | done |

## watchers

| sigil | mark |
| --- | --- |
| list | |
| create | |
| read | |
| update | |
| delete | |
| queue stats | |

## namespaces

| sigil | mark |
| --- | --- |
| list | done |
| create | done |
| disable | done |
| enable | done |
| delete | done |
| nuke | done |

## types

| sigil | mark |
| --- | --- |
| list | |
| create or update | |
| read | |

## plugins

| sigil | mark |
| --- | --- |
| list | done |
| elements | done |
| routes | done |
| read config | |
| update config | |
| logs | |
| pause | done |
| resume | done |
| restart | done |
| enable | done |
| disable | done |

## canvas

By subject this is one signum; by handler it is four (elements, compositions, minimized windows, export). Undecided.

| sigil | mark |
| --- | --- |
| elements list | |
| elements create | |
| elements read | |
| elements delete | |
| compositions list | |
| compositions create | |
| compositions read | |
| compositions delete | |
| minimized windows list | |
| minimized windows add | |
| minimized windows remove | |
| export | |
| export-dom | |

## pulse

| sigil | mark |
| --- | --- |
| schedules list | |
| schedules create | |
| schedules read | |
| schedules update | |
| schedules delete | |
| jobs list | |
| jobs read | |
| jobs executions | |
| jobs children | |
| jobs stages | |
| jobs task logs | |
| execution read | |
| execution logs | |

## attestations

The answer to query is a bare array today, and the cut has nowhere to go but a header. Its sigil gives an object.

| sigil | mark |
| --- | --- |
| query | |
| create | |

## reach

| sigil | mark |
| --- | --- |
| list | done |
| grant | done |
| revoke | done |

## roles

| sigil | mark |
| --- | --- |
| list | done |

## tokens

Under `/auth` with the ceremony, which is routes; split by hand.

| sigil | mark |
| --- | --- |
| list | |
| mint | |
| read | |
| revoke | |
| lift the revocation | |

## users

Under `/auth` with the ceremony, which is routes; split by hand.

| sigil | mark |
| --- | --- |
| list | |
| disable | |
| enable | |

## i

| sigil | mark |
| --- | --- |
| who I am | |
| standing | done |
| step | done |
| disable | |
| enable | |

## am

| sigil | mark |
| --- | --- |
| version | done |
| syscap | done |
| statusline | |
| item | done |

## embeddings

One handler per path. `search` is answered by the embeddings handler and may belong here.

`WONTDO: until post-1.1.0`

| sigil | mark |
| --- | --- |
| generate | done |
| batch | done |
| cluster | |
| clusters | |
| samples | |
| members | |
| memberships | |
| by-source | |
| timeline | |
| info | |
| unembedded | |
| project | |
| projections | |

## vectors

Vector search, a service a plugin provides (ADR-016). Asked over HTTP and by subsystems.

| sigil | mark |
| --- | --- |
| create index | done |
| add | done |
| delete | done |
| search | done |

## search

`WONTDO: until post-1.0.0`

| sigil | mark |
| --- | --- |
| semantic | |

## files

Serve answers bytes, not JSON, so it gives no fields.

| sigil | mark |
| --- | --- |
| upload | |
| serve | |

## python

`CHECKDELETE: i think we can delete this one given how handlers are used, check pyre and stoke.`

| sigil | mark |
| --- | --- |
| execute | |

## prose

server/README.md says prose may be deprecated.
`DELETEME: yes, this entire subsystem is set fro deletion`

| sigil | mark |
| --- | --- |
| tree | |
| read | |
| update | |

## prompt

`DELETEMECHECK: yes, this entire subsystem is set fro deletion, do check if scry uses this or not.`
Seen as a prefix path only.

| sigil | mark |
| --- | --- |
| prompt | |

## element-config

| sigil | mark |
| --- | --- |
| read | |
| write | |

## timeseries

| sigil | mark |
| --- | --- |
| usage | done |

## dev

`CHECKDELETE: is also feels like, we should not want this anymore`

`dev` answers plain text, so it gives no fields.

| sigil | mark |
| --- | --- |
| dev | |
| debug add | |
| debug read | |
| crash-test | |

## logs

`CHECKDELETE: is also feels like, we should not want this anymore`

| sigil | mark |
| --- | --- |
| download | |

## openapi

Once the document is written from the signa this may stop being a sigil.

| sigil | mark |
| --- | --- |
| document | done |

## 「[Fable 5.2] rns」

"this will need to be a QNTX Signum, so very likely is that Agents would actually bbe using that more than the actual D cli, but the cli is still usefull for reference i would say"

「[Opus 5.5] The calls of the remote-notification-service's ActivityService ([teranos/ios-common `proto/rns/v1/rns.proto`](https://github.com/teranos/ios-common/blob/main/proto/rns/v1/rns.proto)), each agent its own caller.」

| sigil | mark |
| --- | --- |
| Start | done |
| Feed | done |
| Ask | done |
| Answer | done |
| End | done |

## Routes, not sigils

Decided in ADR-039. No signum holds them and no tool is made for them.

| route | mark |
| --- | --- |
| .well-known | wont |
| the /auth ceremony | wont |
| / and /health | wont |
| /g/ | wont |
| /s/ | wont |
| the sockets | wont |
| /mcp | wont |
