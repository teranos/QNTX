STATUS: In development, finishing #1992
DATE: 2026-12-15
# QNTX Skills Provider

[[Skill]] - [[Skill Binding|Binding]] - [[Skill Consequence|Consequence]]

Skills as first-class concept in QNTX, used across:

- [[Ground Institute]]
- [[Obsidian]] through [[QNTX-Provenance]]
- with observability and actual usage informing what gets built and maintained.

- Skill's aren't workflows, but they can be used by workflows (like [[ritual|rituals]]).
- Should be agnostic reusable portable packages.
- Should have no opinion on core instructions.
- Effective skills are grounded in real expertise. 
- The key is feeding domain-specific context into the creation process.

Improve One Skill and it's flexibility, move sequencing to workflows, better shared skills make for more varied but still controlled Agentic AI workflow execution with different branching.

- [ ] check if https://github.com/microsoft/agent-framework-go/tree/main makes sense for us. 

- [ ] The [[Skill]] as a proper QNTX Abstraction, built on [[ADR-049-Obsidian]]
	- [ ] https://github.com/teranos/QNTX/pull/1971
- [ ]  The [[Skill]] as a [[code| Ground Code]] abstraction, start with Skills observability.
- [ ] [[Skill Consequence]]
	- [ ] How is it discovered?
	- [ ] When are skills invoked?
	- [ ] Where do skills go wrong or inefficient?

- [ ] Manage all Skills in the Obsidian. each in a Directory with their respective `SKILL.md`
	- [ ] [[Skill Binding]]
- [ ] Find out based on our [[Read Demand]], for good skills candidates that keep having **consequence**, I want to know about that. 

- [ ] Just like, in general, make sure Agent sessions perform more opportunistic data collection using [[Datapunt]]
	- [ ] Because we can serve it's skill via the Node right?

- [ ] Find our our Q Node usage and see what we need to do for better [[A2A]] served skills.

- [ ] easily provide and make discoverable for agent's on [[ADR-059-Harness-is-a-Plugin]]

- [ ] Finish QNTX Skills ADR 062