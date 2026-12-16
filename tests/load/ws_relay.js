import http from 'k6/http';
import ws from 'k6/ws';
import { check, sleep } from 'k6';
import { Counter, Rate, Trend } from 'k6/metrics';

const BASE_HTTP = __ENV.BASE_HTTP_URL || 'http://127.0.0.1:8080';
const BASE_WS = __ENV.BASE_WS_URL || 'ws://127.0.0.1:8080';

const relayRoundTripMs = new Trend('ws_relay_rtt_ms', true);
const relaySuccessRate = new Rate('ws_relay_success');
const rateLimit429Count = new Counter('ratelimit_429_observed');

export const options = {
  scenarios: {
    health_probes: {
      executor: 'constant-vus',
      vus: 3,
      duration: '15s',
      exec: 'probeEndpoints',
    },
    ws_room_relay: {
      executor: 'ramping-vus',
      startVUs: 2,
      stages: [
        { duration: '5s', target: 10 },
        { duration: '10s', target: 20 },
        { duration: '5s', target: 0 },
      ],
      exec: 'relayRoundTrip',
    },
    rate_limit_enforcement: {
      executor: 'shared-iterations',
      vus: 1,
      iterations: 15,
      startTime: '2s',
      exec: 'verifyRateLimit',
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.02'],
    ws_relay_success: ['rate>0.98'],
    ws_relay_rtt_ms: ['p(95)<150'],
    ratelimit_429_observed: ['count>0'],
  },
};

export function probeEndpoints() {
  const h = http.get(`${BASE_HTTP}/healthz`);
  check(h, { 'healthz 200': (r) => r.status === 200 });

  const r = http.get(`${BASE_HTTP}/readyz`);
  check(r, { 'readyz 200': (r) => r.status === 200 });

  const m = http.get(`${BASE_HTTP}/metrics`);
  check(m, {
    'metrics 200': (res) => res.status === 200,
    'metrics contains active_rooms': (res) => res.body.includes('gatekeeper_active_rooms'),
  });
  sleep(0.5);
}

export function relayRoundTrip() {
  // Simulates distinct client IPs behind a trusted proxy so per-IP limiter doesn't throttle distinct test rooms.
  const oct3 = (__VU % 250) + 1;
  const oct4 = (__ITER % 250) + 1;
  const clientIp = `198.51.${oct3}.${oct4}`;
  const params = { headers: { 'X-Forwarded-For': clientIp } };

  let ok = false;
  const hostRes = ws.connect(`${BASE_WS}/ws?role=host`, params, function (hostSocket) {
    hostSocket.on('message', function (raw) {
      const msg = JSON.parse(raw);
      if (msg.type === 'room_info' && msg.roomCode) {
        const sentAt = Date.now();
        const guestRes = ws.connect(
          `${BASE_WS}/ws?role=guest&code=${msg.roomCode}`,
          { headers: { 'X-Forwarded-For': `203.0.${oct3}.${oct4}` } },
          function (guestSocket) {
            guestSocket.on('open', function () {
              guestSocket.send(JSON.stringify({ type: 'submit_command', command: 'encrypted-cmd-payload' }));
            });
            guestSocket.on('message', function (gRaw) {
              const gMsg = JSON.parse(gRaw);
              if (gMsg.type === 'stdout' && gMsg.data === 'encrypted-out-payload') {
                relayRoundTripMs.add(Date.now() - sentAt);
                ok = true;
                guestSocket.close();
                hostSocket.close();
              }
            });
          }
        );
        check(guestRes, { 'guest ws 101': (r) => r && r.status === 101 });
      } else if (msg.type === 'submit_command' && msg.command === 'encrypted-cmd-payload') {
        hostSocket.send(JSON.stringify({ type: 'stdout', data: 'encrypted-out-payload' }));
      }
    });

    hostSocket.setTimeout(function () {
      hostSocket.close();
    }, 3000);
  });

  check(hostRes, { 'host ws 101': (r) => r && r.status === 101 });
  relaySuccessRate.add(ok);
}

export function verifyRateLimit() {
  const res = http.get(`${BASE_HTTP}/ws?role=guest&code=DOESNOTEXIST`, {
    headers: { 'X-Forwarded-For': '203.0.113.250' },
    responseCallback: http.expectedStatuses(400, 429),
  });
  if (res.status === 429) {
    rateLimit429Count.add(1);
  }
}
