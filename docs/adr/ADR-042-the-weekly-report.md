# ADR-042: The weekly report

Date: 2026-09-25
Status: Proposed, Update Requested, may do it, probably not, is likely to be candidate for what would be Scheduled agents. or Schedules in general. like [[ADR-028-Schedules]], Isn't ADR-28 actually the thing that want's to be used? like the way this feature is now, today, it seems like a simple weekly schedule, like, i cant even interact with this, or it doesnt feel like it, or its not intuitive, and the feat is broken somehow anyways, or its not clear that sentry isnt healthy, and . well, i could keep going at this. So, yeah, should this really ever have been an ADR ? it;s like very user dependent as well, not all Node operators would want the weekly Node health mail, so...



brandon: "so, i do receive the e-mail, but there are errors in there about trying to reach sentry or something, so. yeah, and also, i do feel like the NODE Agent should be receiving this as well, so i receive it, and the NODE Agent at the same time, so, while it is working on it, i have a chance to direct it while it's going through some kind of weekly analysis. And this should by like, Dynamic, and, I guess as a USER i want to be able to interact with this and set it change the prompt, etc, in the Agent Element"

"let's say QNTX also has it's own built in messages it would like to send sometimes via email"

"for a user that is one of the root identities, i want to receive a weekly report."
"y attestations got created per namespace"
"x users registered per namespace"
"z node restarts"
"downtime over last week"
"downtime over last 3 weeks"
"CPU over 7 days graph"
"MEM over 7 days graph"
"boot.subsystem.took over 7 days"
"7d total host.net.in"
"7d total host.net.out"
"query took over 7d, top three slowest query"
"host swap over 7d graph"
"top 3 4xx, top 3 5xx"
"top 3 handler failures"
"can you do it please to the degree that is feasible given sentry access?"

"I WANT TO SEE THE THREE MOST FREQUENTLY OCCURING ONES"
"AND FOR HANDLER THE SAME"
"I WANT TO SEE WHAT WAS TRIED TO ACCESS INSTEAD"

- The 4xx and 5xx are the three paths asked for most, with their status.
- The handler failures are the three errors handlers failed with most, with
  the handler.
- Neither shows how often.

## 「[Fable 5.2] 2026-12-24: the mail is chronographs」

"tallies dont say a lot you know ?"

"all of this is much better doable using a teranos/chronograph svg"

"gtaph is not showing what the vertical axis is"

"a restart is a line, a vertical line the way you can draw with chronograph and downtime is an area"

"i am saying, CPU, MEM, SWAP are one chronograph, and in that same chronogrpah you also see when downtime and when restarts"

"in my view the lines can be between yellow and purple, purple being a longer boot time restart than yellow, which is more normal ."

"just show a small legend"

"the tally cancer about attestations"
"but dont fucking delete iyt"

"they become one chronograph over the week"

"per QNTX, no clusterwide combined view, just show each one."

「[Fable 5.2] Of "Error events Sentry took and dropped": "remove this". Of "Users registered per namespace": "Useless". Of "Top 3 4xx, Top 3 5xx, Top 3 error lines, Top 3 handler failures": "also useless".」

"now i dont want the node agenty to get it"

"via Pyre"
"so you would need to build something like capy, for pyre with the right things installed."

- 「[Fable 5.2] The mail is the node under its name and DID, then three chronographs of its week: CPU, memory and swap with each restart as a line and downtime as an area; attestations created per namespace; network and query time.」
- 「[Fable 5.2] A mail shows no SVG, so each is a picture, drawn by the `chronopy` plugin ([teranos/chronograph](https://github.com/teranos/chronograph/tree/main/chronopy)). A chart that is not drawn says why where it would have stood.」
- 「[Fable 5.2] What was agreed is the artifact "The weekly cluster mail", version F.」

## Where each part is read from

- 「[Fable 5.2] The node's own records: when each attestation was made, per namespace, and」
  「[Fable 5.2] when the node started (`node:started`).」
- 「[Fable 5.2] Sentry: CPU, memory, swap, host.net.in and host.net.out, three hours a point;」
  「[Fable 5.2] how long each boot took (`boot.subsystem.took`, a boot a trace); the slowest query」
  「[Fable 5.2] of each half hour; and downtime.」
- 「[Fable 5.2] A query is not a mark each: a node can time thousands in a week and Sentry answers a」
  「[Fable 5.2] hundred rows a question. In the week to 24 December 2026 Sentry held 14,404 of k's and」
  「[Fable 5.2] 20 of q's. The first mail made this way asked for both, and took q five and a half」
  「[Fable 5.2] minutes.」
- 「[Fable 5.2] Downtime is each half hour in which the node sent Sentry no CPU reading: the」
  node's own view of being down, sampled once a minute.
- 「[Fable 5.2] The week ends where the last whole three hours ended, so the header and the charts」
  「[Fable 5.2] name the same week. One that ended at the minute the mail was made was drawn up to」
  「[Fable 5.2] three hours short.」
- 「[Fable 5.2] Making it took q 100 seconds on 24 December 2026, 92 of them reading when each」
  「[Fable 5.2] attestation of the week was made: a store hands back whole attestations only.」
- The report goes to the ROOT User's primary address through MailService
  (ADR-041), and is attested like any other mail.

## Not done

- 「[Fable 5.2] K, L and T beside Q in one mail: a node mails its own week.」
- 「[Fable 5.2] CPU, memory and swap from Mycelia, which owns the machine. They are read from Sentry, which only Q sends them to.」
- 「[Fable 5.2] Which query each mark is. No query's text is recorded.」
- Downtime as seen from outside the box.
- 「[Fable 5.2] A store that answers how many attestations were made in each three hours.」
