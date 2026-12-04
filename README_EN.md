<div align="center">
  <img src="docs/assets/banner.png" alt="CostGauge · AI Cost Governance" width="100%">
</div>

<h1 align="center">CostGauge · AI Cost Governance</h1>

<p align="center"><b>English</b> · <a href="README.md">简体中文</a></p>

<p align="center">
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache%202.0-C2410C.svg"></a>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.22%2B-00ADD8.svg">
  <img alt="Platform" src="https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-2F5BFF.svg">
  <img alt="Self-hosted" src="https://img.shields.io/badge/Self--hosted-100%25-0B8F5A.svg">
  <img alt="Sources" src="https://img.shields.io/badge/Sources-43-0F0F0D.svg">
</p>

<p align="center"><b>See every cent of AI spend. Govern every agent.</b><br>
Self-hosted AI usage capture & cost governance — 43 coding tools auto-ingested,<br>
personal savings + team budgets, alerts, reconciliation, policies & audit in one binary. Metadata only, nothing leaves your machine.</p>

<p align="center"><a href="#the-problem">Problem</a> · <a href="#see-it">See it</a> · <a href="#understand-it">Understand</a> · <a href="#fix-it">Fix it</a> · <a href="#team">Team</a> · <a href="#always-in-view">Tray</a> · <a href="#install">Install</a></p>

---

## The problem

Your bill gives you a month total. It does not break that down by project, by model or by task, and it does not show which part was wasted.

Claude Code, Codex, Cursor and the rest each write a session file every time you use them, holding every token and model call. **CostGauge reads those files and produces the breakdown** — read-only on your disk, metadata only; no prompts, code, or responses.

## See it

Open it and you get one page: what you spent this month, how much budget is left, and whether anything is off.

<img src="docs/assets/readme/overview.png" alt="Overview" width="100%">

Today, yesterday, 7-day average, forecast to month-end, a 130-day activity heatmap and the month's trend — all from data that actually happened on your machine.

## Understand it

Every cent splits four ways — **by person / project / model / tool** — down to a single session and call.

<img src="docs/assets/readme/usage.png" alt="Usage" width="100%">

Cache hit rate, one-shot rate, month-over-month — not just how much, but whether it was worth it.

## Fix it

```bash
meter optimize              # 26 detectors, A–F health score
meter optimize --apply      # write files (backup + journal)
meter act undo <id>         # drift-checked rollback
```

Read/write ratio, redundant re-reads, unused MCP servers, an overgrown CLAUDE.md, heavy context, low cache hit — each finding is graded, and tells you what the fix saves and how to revert.

## Team

Personal is clear; then the team problems surface: who is over budget, whether the invoice matches reality, whether a secret left the building. CostGauge handles that layer too.

<img src="docs/assets/readme/budgets.png" alt="Team governance" width="100%">

- **Budgets / alerts**: five scopes, 7 metrics × webhook/Slack/SMTP/console, local blocking on overrun (`guard check`, offline 72h grace).
- **Reconciliation**: ledger vs vendor invoice, alert when variance > 5%, monthly close frozen by content hash.
- **Policies**: Ed25519-signed, verified client-side (team / version / validity / expiry).
- **Audit**: JSONL hash chain, verifiable with `?verify=1`.
- **Roles**: members see themselves, admins see everything, finance is read-only — the same gating for pages and the tray panel.

The team server `meterd` is a single binary you self-host: JSONL by default, SQLite or Postgres when you scale.

## Always in view

Closing the window doesn't quit — it hides to the system tray (owl icon). One click pops an **animated multi-tab panel**: budget ring, month-over-month, daily bars, model share.

<div align="center"><img src="docs/assets/readme/panel.png" alt="Tray panel" width="46%"></div>

Toggle real-exit under Settings → "Run in background". The panel renders per role — members see personal only, admins/finance get a team section.

## Architecture

<img src="docs/assets/readme/architecture.png" alt="Architecture" width="100%">

Capture (43 sources, read-only, metadata only) → pricing (offline snapshot, five cost bases) → governance (`meterd`: re-price, budgets, signed policies, alerts, reconciliation, hash-chain audit) → presentation (CLI, frameless desktop console + tray panel, VS Code / Cursor extension).

## Install

**Windows (recommended)**: download `CostGauge-Setup-*.exe` and run the branded wizard — installs to a non-C drive, creates shortcuts, optional autostart, registers an Add/Remove Program entry.

**From source (Go 1.22+)**

```bash
git clone https://github.com/<your-name>/costgauge.git
cd costgauge
./build.sh            # macOS / Linux (Windows: .\build.ps1)
```

```bash
./bin/meter demo     # 30 days of demo data
./bin/meter          # interactive console
```

## Privacy

Read-only on local files; metadata only — no prompts, code or responses. The server ingests events only; tokens never reach the frontend. Listens on `127.0.0.1` by default.

## License

[Apache-2.0](LICENSE)