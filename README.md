# 🛡️ Gatekeeper Shell

> A **secure, collaborative, remote terminal wrapper** for your POSIX-style shell. Share your terminal with guests — but you decide what runs.

🌐 **Website:** [vishalraut2106.github.io/go-gatekeeper](https://vishalraut2106.github.io/go-gatekeeper/)

[![Contributor CI](https://github.com/VishalRaut2106/go-gatekeeper/actions/workflows/ci.yml/badge.svg)](https://github.com/VishalRaut2106/go-gatekeeper/actions/workflows/ci.yml)
[![NPM Version](https://img.shields.io/npm/v/gatekeeper-shell?style=flat-square&logo=npm)](https://www.npmjs.com/package/gatekeeper-shell)
[![NPM Downloads](https://img.shields.io/npm/dm/gatekeeper-shell?style=flat-square&logo=npm&color=red)](https://www.npmjs.com/package/gatekeeper-shell)
[![Go Version](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat-square&logo=go)](https://go.dev/dl/)
[![License](https://img.shields.io/badge/License-MIT-blue?style=flat-square)](LICENSE)

[![GitHub Stars](https://img.shields.io/github/stars/VishalRaut2106/go-gatekeeper?style=flat-square&logo=github&color=yellow)](https://github.com/VishalRaut2106/go-gatekeeper/stargazers)
[![GitHub Forks](https://img.shields.io/github/forks/VishalRaut2106/go-gatekeeper?style=flat-square&logo=github&color=blue)](https://github.com/VishalRaut2106/go-gatekeeper/network/members)
[![GitHub Issues](https://img.shields.io/github/issues/VishalRaut2106/go-gatekeeper?style=flat-square&logo=github&color=red)](https://github.com/VishalRaut2106/go-gatekeeper/issues)
[![PRs Welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg?style=flat-square)](https://github.com/VishalRaut2106/go-gatekeeper/pulls)
[![Go Report Card](https://goreportcard.com/badge/github.com/VishalRaut2106/go-gatekeeper?style=flat-square)](https://goreportcard.com/report/github.com/VishalRaut2106/go-gatekeeper)
[![GitHub Contributors](https://img.shields.io/github/contributors/VishalRaut2106/go-gatekeeper?style=flat-square)](https://github.com/VishalRaut2106/go-gatekeeper/graphs/contributors)

[![NPM](https://nodei.co/npm/gatekeeper-shell.png?downloads=true&downloadRank=true)](https://nodei.co/npm/gatekeeper-shell/)

---

## 🌟 What Is This?

**Gatekeeper Shell** is a Go-powered secure relay system that wraps your local terminal and exposes it safely to guests.

| Role | Capabilities |
|------|-----------------|
| **Host** | Full terminal ownership. keystone inputs go directly to shell stdin. Approves or denies guest commands before execution. |
| **Guest** | Interactive viewing. Can type commands, which are queued and only run once approved by the host. |

---

## ✨ Features

- **🔒 Host-Gated Execution** — Guests cannot execute commands without host confirmation.
- **⚡ Real-Time WebSockets** — Seamless streaming of stdout/stderr directly to the browser UI.
- **📦 Zero-Install Client** — Run hosts/guests instantly via `npx gatekeeper-shell`.
- **🖥️ Premium Glassmorphic Terminal** — Modern UI with Dark Mode, customized typography, and window layout.
- **📊 Relaying Observability** — Built-in `/health` and `/stats` JSON endpoints on the relay server.
- **🛡️ Provenance Signed** — Verified cryptographic builds published directly to npm registry.

---

## 🚀 Quick Start (Using npm)

To host a session instantly using the pre-compiled binary wrapper:

```bash
npx gatekeeper-shell
```

To run the client as a guest or target a self-hosted relay server:
```bash
# Join a session
npx gatekeeper-shell join <session-code>

# Connect using a custom relay server
npx gatekeeper-shell host --server wss://your-relay-server.com/ws
```

---

## 🛠️ Self-Hosting the Relay Server

If you want to deploy your own secure relay server (e.g. on Render, Fly.io, or Heroku):

### 1. Build and Run Server
```bash
go run ./cmd/server
```
The server starts at `http://localhost:8080` by default.

### 2. Connect CLI Client to Server
```bash
go run ./cmd/cli host --server ws://localhost:8080/ws
```

---

## 📊 Observability

The relay server exposes operational health and Prometheus metrics endpoints:
* **`GET /healthz`** (alias `/health`): Liveness probe returning uptime, active room count, total connections, and application version.
* **`GET /readyz`**: Readiness probe returning `200 OK` while accepting traffic and `503 Service Unavailable` during `SIGTERM` graceful draining.
* **`GET /stats`**: Lists metadata on active rooms without leaking session codes.
* **`GET /metrics`**: Prometheus exposition endpoint (active rooms, host/guest connections, WS upgrade outcomes & handshake duration histogram, rate-limit drops, slow-consumer drops, history replay counts, relayed message counts by type, and HTTP request latency histograms).

---

## 🏗️ Architecture Evolution

### Legacy / Baseline Architecture (v2.2.0)

```mermaid
flowchart LR
    CLI["Go CLI Host\n(cmd/cli)\nAES-GCM E2EE"] -->|WSS| Render["Render Free Tier\nGo Binary (1 instance)\ncmd/server/main.go\nIn-Memory rooms map"]
    Browser["Web Guest\n(web/shell.js)\nxterm.js + WebCrypto"] -->|WSS| Render
    GHPages["GitHub Pages\n(website/)"] -.-> Browser
    Auto["automation-server\n(Docker Compose / SQLite)\nSeparate npm monitor"] -.->|npm registry| NPM["npm Registry\n(gatekeeper-shell)"]
```

### Cloud-Native DevOps Architecture (Evolved)

```mermaid
flowchart TB
    subgraph Clients["Clients (Zero-Trust E2EE Boundary)"]
        CLI["Go CLI Host/Guest\n(cmd/cli)"]
        Web["Browser Guest\n(web/ + SRI Pinned xterm)"]
    end

    subgraph Edge["Edge / Reverse Proxy"]
        Nginx["Nginx Reverse Proxy\nTLS / WS Upgrade / IP Rate Limit\nBlocks public /metrics"]
    end

    subgraph Compute["Relay Tier (Single-Node Render Free OR Multi-Replica K8s / AWS)"]
        Pod1["gatekeeper-relay Pod 1\nDistroless Non-Root (<25MB)\n/ws /healthz /readyz /metrics"]
        Pod2["gatekeeper-relay Pod N\n(K8s HPA Replica)"]
        Redis["Optional Redis Pub/Sub\n(Local Compose / kind / Free Tier)"]
    end

    subgraph Observability["SRE Observability, IaC & Supply Chain"]
        Prom["Prometheus + Alertmanager"]
        Graf["Grafana Dashboards"]
        CI["GitHub Actions + GHCR\nTrivy + SBOM + Cosign + kind + k6 + Terraform"]
    end

    CLI -->|WSS| Nginx
    Web -->|HTTPS/WSS| Nginx
    Nginx -->|Proxy /ws| Pod1
    Nginx -->|Proxy /ws| Pod2
    Pod1 <-->|Pub/Sub when REDIS_URL set| Redis
    Pod2 <-->|Pub/Sub when REDIS_URL set| Redis
    Prom -->|Scrape /metrics| Pod1
    Prom -->|Scrape /metrics| Pod2
    Prom --> Graf
    CI -.->|Builds, Scans, Signs & Verifies| Pod1
```

---

## 🐳 Local DevOps Stack (Docker Compose + SRE Observability)

Run the full production-parity stack (Nginx reverse proxy, Go relay server, Redis Pub/Sub, Prometheus, Alertmanager, and provisioned Grafana dashboards) with one command:

```bash
docker compose up -d --build
# Scale horizontally across multiple relay instances backed by Redis Pub/Sub:
docker compose up -d --scale gatekeeper-relay=2
```

* **Relay UI / WebSocket Gateway (Nginx):** `http://localhost:8080` (`/metrics` blocked externally with `403`)
* **Prometheus:** `http://localhost:9090`
* **Alertmanager:** `http://localhost:9093`
* **Grafana:** `http://localhost:3000`

See [docs/benchmarks.md](docs/benchmarks.md) for `k6` WebSocket load testing instructions and [infra/terraform/README.md](infra/terraform/README.md) for Free-Tier AWS & zero-card Terraform IaC setup.

---

## 📁 Repository Structure

```
go-gatekeeper/
├── cmd/
│   ├── cli/                 # CLI Client (E2EE AES-GCM + local PTY wrapper)
│   └── server/              # Go WebSocket Relay entrypoint + -healthcheck probe
├── internal/
│   ├── config/              # Env config, trusted proxy CIDRs & build version
│   ├── metrics/             # Prometheus metrics registry & handler
│   └── relay/               # Room hub, rate limiter, idle TTL & Redis Pub/Sub broker
├── deploy/helm/             # Kubernetes Helm chart (HPA, PDB, NetworkPolicy, Redis)
├── infra/terraform/         # Terraform IaC (aws/ free-tier + free-platform/)
├── nginx/                   # Reverse proxy config (WS Upgrade, rate limit, /metrics ACL)
├── prometheus/              # Scrape config, alert rules & Alertmanager config
├── grafana/provisioning/    # Pre-built Prometheus datasource & SRE dashboard JSON
├── tests/load/              # k6 WebSocket throughput & rate-limit test suite
├── automation-server/       # npm automation & growth monitoring server
├── web/                     # Browser terminal UI (xterm.js + WebCrypto E2EE)
├── website/                 # GitHub Pages landing & docs site
├── npm/                     # Binary wrapper & SHA-256 verification for npx
├── Dockerfile               # Multi-stage distroless non-root Go relay image
├── docker-compose.yml       # Local Nginx + Relay + Redis + Prometheus + Grafana stack
├── render.yaml              # Render Free Docker Web Service blueprint
└── .github/workflows/       # CI, container scan/sign, kind K8s, k6 load & Terraform CI
```

---

## 🤝 Contributing

Contributions are welcome! Please check out [CONTRIBUTING.md](CONTRIBUTING.md) to get started with local builds, coding style, and PR reviews.

---

## 📜 License

Distributed under the [MIT License](LICENSE).

