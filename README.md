# [+](ats/README.md)  [=](docs/predicates.md)  [꩜](pulse/README.md)  [≡](internal/config/README.md)  [⋈](ats/ax/README.md)  ⟶

[![Go Tests](https://github.com/teranos/QNTX/actions/workflows/go.yml/badge.svg)](https://github.com/teranos/QNTX/actions/workflows/go.yml)
[![Rust](https://github.com/teranos/QNTX/actions/workflows/rs.yml/badge.svg)](https://github.com/teranos/QNTX/actions/workflows/rs.yml)
[![TypeScript](https://github.com/teranos/QNTX-Web/actions/workflows/ts.yml/badge.svg)](https://github.com/teranos/QNTX-Web/actions/workflows/ts.yml)
[![Nix Image](https://github.com/teranos/QNTX/actions/workflows/nix-image.yml/badge.svg)](https://github.com/teranos/QNTX/actions/workflows/nix-image.yml)

## Installation

See [Installation Guide](docs/installation.md) for all installation methods including Nix, Docker, and building from source.

## Configuration

See [config package](internal/config/README.md) for details on multi-source configuration and precedence.

## ATS - System of Record

QNTX is built on [ATS](ats/README.md) — everything reaches signed attestations through it.

## Ground Code

- 「[Opus 5.5] [ground](https://github.com/Ground-Institute/Ground-Code)」

## Testing

```bash
# first make ats
make ats
# go, fast tests during development.
make test
```

The frontend is [QNTX-Web](https://github.com/teranos/QNTX-Web); the phone and desktop shell is [QNTX-App](https://github.com/teranos/QNTX-App).
- [elements](https://github.com/teranos/elements)


Works with:

- [Nix](https://nixos.org/)
- [Obsidian](https://obsidian.md/)
- [Sentry](https://sentry.io/)
- [OpenTelemetry](https://opentelemetry.io/)
  
- [AWS](https://aws.amazon.com/)
  
- [GitHub](https://github.com/)
  
- [Claude](https://claude.com/product/claude-code)
- [Codex](https://github.com/openai/codex)
- [Agy](https://antigravity.google/)
- [Pi](https://pi.dev/)

- [Jev](https://typesafe.ai/blog/introducing-system-one-models-and-jev)

- [Otari](https://otari.ai/)
- [OpenRouter](https://openrouter.ai/)

- [Supabase](https://supabase.com/)
- [DuckDB](https://duckdb.org/)
