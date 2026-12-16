import http from 'k6/http';
import { WebSocket } from 'k6/experimental/websockets';
import { setTimeout, clearTimeout } from 'k6/experimental/timers';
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
        { duration: '10s', target: 15 },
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
    ws_relay_success: ['rate>0.95'],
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
    'metrics contains active_rooms': (res) => res.body && res.body.includes('gatekeeper_active_rooms'),
  });
  sleep(0.5);
}

export function relayRoundTrip() {
  const oct2 = (__VU % 200) + 1;
  const oct3 = (Math.floor(__ITER / 250) % 250) + 1;
  const oct4 = (__ITER % 250) + 1;
  const hostIp = `10.${oct2}.${oct3}.${oct4}`;
  const guestIp = `172.${16 + (__VU % 15)}.${oct3}.${oct4}`;

  let ok = false;
  let recorded = false;
  let guestWs = null;
  let sentAt = 0;

  const hostWs = new WebSocket(`${BASE_WS}/ws?role=host`, null, {
    headers: { 'X-Forwarded-For': hostIp },
  });

  function finish() {
    if (!recorded) {
      recorded = true;
      relaySuccessRate.add(ok);
    }
    try {
      if (guestWs) guestWs.close();
    } catch (_) {}
    try {
      hostWs.close();
    } catch (_) {}
  }

  const guard = setTimeout(() => {
    finish();
  }, 3000);

  hostWs.onmessage = function (ev) {
    const msg = JSON.parse(ev.data);
    if (msg.type === 'room_info' && msg.roomCode) {
      sentAt = Date.now();
      guestWs = new WebSocket(`${BASE_WS}/ws?role=guest&code=${msg.roomCode}`, null, {
        headers: { 'X-Forwarded-For': guestIp },
      });

      guestWs.onopen = function () {
        guestWs.send(JSON.stringify({ type: 'submit_command', command: 'encrypted-cmd-payload' }));
      };

      guestWs.onmessage = function (gEv) {
        const gMsg = JSON.parse(gEv.data);
        if (gMsg.type === 'stdout' && gMsg.data === 'encrypted-out-payload') {
          relayRoundTripMs.add(Date.now() - sentAt);
          ok = true;
          clearTimeout(guard);
          finish();
        }
      };

      guestWs.onerror = function () {
        clearTimeout(guard);
        finish();
      };
    } else if (msg.type === 'submit_command' && msg.command === 'encrypted-cmd-payload') {
      hostWs.send(JSON.stringify({ type: 'stdout', data: 'encrypted-out-payload' }));
    }
  };

  hostWs.onerror = function () {
    clearTimeout(guard);
    finish();
  };

  hostWs.onclose = function () {
    clearTimeout(guard);
    if (!recorded) {
      recorded = true;
      relaySuccessRate.add(ok);
    }
  };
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
