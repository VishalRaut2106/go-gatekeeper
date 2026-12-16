# Relay Benchmarks & Load Testing (`k6`)

`go-gatekeeper` uses [k6](https://k6.io/) to benchmark end-to-end WebSocket room creation, bidirectional encrypted message relay round-trip latency (`guest -> relay -> host -> relay -> guest`), HTTP health/metrics endpoint latency, and per-IP rate-limiter enforcement.

## Running Locally

Start the relay stack via Docker Compose (or standalone container):

```bash
docker compose up -d --build
```

Run the k6 suite via Docker (no local k6 installation required):

```bash
docker run --rm --network host \
  -v "${PWD}/tests/load:/scripts:ro" \
  grafana/k6:0.54.0 run \
  --summary-trend-stats="avg,min,med,p(90),p(95),p(99),max" \
  -e BASE_HTTP_URL=http://127.0.0.1:8080 \
  -e BASE_WS_URL=ws://127.0.0.1:8080 \
  /scripts/ws_relay.js
```

## Scenarios & Threshold SLIs (`tests/load/ws_relay.js`)

| Scenario | Executor | What It Verifies | Threshold Gate |
| :--- | :--- | :--- | :--- |
| `health_probes` | 3 constant VUs (15s) | `/healthz`, `/readyz`, and `/metrics` availability | `http_req_failed < 2%` |
| `ws_room_relay` | Ramping 2 -> 20 VUs (20s) | Host WS room creation + Guest WS join + full E2EE-envelope round-trip | `ws_relay_success > 98%`, `p(95) < 150ms` |
| `rate_limit_enforcement` | 15 rapid requests from one IP | Verifies `429 Too Many Requests` triggers after burst=10 | `ratelimit_429_observed > 0` |

## CI Benchmark Automation

`.github/workflows/load-test.yml` builds the distroless relay container, starts it, executes `tests/load/ws_relay.js`, and records `docker stats` + `gatekeeper_*` Prometheus counters into the GitHub Actions job summary.

> Record actual CI/local run output (p50/p95/p99 `ws_relay_rtt_ms`, peak RSS memory from `docker stats`) here after executing the workflow against a running container.
