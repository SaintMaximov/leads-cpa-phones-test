import { sleep } from 'k6';
import exec from 'k6/execution';
import http from 'k6/http';
import { Counter, Trend } from 'k6/metrics';
import { phonesFor, prepareOffers, resultCounts, terminalStatuses } from './data.js';
import { drainSeconds, loadProfile, pollSeconds, scenarioOptions } from './profiles.js';

const profile = loadProfile(__ENV.PROFILE || 'baseline');
const phases = Object.fromEntries(profile.phases.map(phase => [phase.name, phase]));
const offers = prepareOffers(profile);
const hosts = ['http://app-a:8080', 'http://app-b:8080'];
const routes = ['a_to_b', 'b_to_a'];
const failures = ['post_rejected', 'get_rejected', 'post_transport', 'get_transport', 'invalid_responses', 'unexpected_pairs'];
const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i;

const started = new Counter('checks_started');
const settled = new Counter('checks_settled');
const accepted = new Counter('checks_accepted');
const acceptedPhones = new Counter('phones_accepted');
const completed = new Counter('checks_done');
const invalid = new Counter('invalid_responses');
const unexpected = new Counter('unexpected_pairs');
const toDone = new Trend('time_to_done', true);
const pairs = Object.fromEntries(terminalStatuses.map(status => [status, new Counter(`pairs_${status}`)]));

function methodMetrics(method) {
  return {
    calls: new Counter(`${method}_calls`),
    ok: new Counter(`${method}_ok`),
    rejected: new Counter(`${method}_rejected`),
    clientErrors: new Counter(`${method}_4xx`),
    serverErrors: new Counter(`${method}_5xx`),
    transport: new Counter(`${method}_transport`),
    duration: new Trend(`${method}_duration`, true),
  };
}
const post = methodMetrics('post');
const get = methodMetrics('get');

export const options = {
  scenarios: scenarioOptions(profile),
  throw: true,
  maxRedirects: 0,
  // Neither raw URLs nor transport error strings belong in metric exports.
  systemTags: ['name', 'method', 'status', 'scenario'],
  summaryTrendStats: ['p(95)', 'p(99)'],
  thresholds: {
    dropped_iterations: ['count==0'],
    checks_started: [`count==${profile.planned}`],
    checks_settled: [`count==${profile.planned}`],
    checks_done: [`count==${profile.planned}`],
    phones_accepted: [profile.name === 'baseline' ? `count>=${60 * profile.duration}` : 'count>0'],
    ...Object.fromEntries(failures.map(metric => [metric, ['count==0']])),
    ...Object.fromEntries(routes.map(route => [`checks_done{route:${route}}`, ['count>0']])),
    // k6 includes tagged counters in the custom summary when referenced by a threshold.
    ...Object.fromEntries(profile.phases.length > 1 ? profile.phases.flatMap(({ name }) =>
      ['checks_started', 'checks_accepted', 'checks_done'].map(metric => [`${metric}{scenario:${name}}`, ['count>=0']])) : []),
  },
};

function request(method, url, body, expected, metrics, params) {
  metrics.calls.add(1);
  let response;
  try {
    response = http.request(method, url, body, params);
  } catch {
    // Do not log: the exception can contain the check UUID in the request URL.
    metrics.transport.add(1);
    return null;
  }
  metrics.duration.add(response.timings.duration);
  if (response.status !== expected) {
    metrics.rejected.add(1);
    if (response.status >= 500 && response.status < 600) metrics.serverErrors.add(1);
    if (response.status >= 400 && response.status < 500) metrics.clientErrors.add(1);
    return null;
  }
  metrics.ok.add(1);
  return response;
}

function json(response) {
  try {
    return JSON.parse(response.body);
  } catch {
    return null;
  }
}

export default function () {
  const phase = phases[exec.scenario.name];
  const iteration = phase.offset + exec.scenario.iterationInTest;
  const replica = iteration % hosts.length;
  const phones = phonesFor(iteration, profile.phoneCount, profile.name === 'baseline');
  const body = JSON.stringify({ phones, offers: profile.offers });
  const end = exec.scenario.startTime + profile.seconds * 1000;
  const cutoff = end + drainSeconds * 1000;
  const sent = Date.now();
  if (sent >= end) return;

  started.add(1);
  try {
    const created = request('POST', `${hosts[replica]}/checks`, body, 202, post, {
      timeout: `${cutoff - sent}ms`,
      headers: { 'Content-Type': 'application/json' },
      tags: { name: 'POST /checks' },
    });
    if (!created) return;
    accepted.add(1);
    acceptedPhones.add(phones.length);
    const id = json(created)?.id;
    if (typeof id !== 'string' || !uuid.test(id)) {
      invalid.add(1);
      return;
    }

    pollResult(hosts[1 - replica], id, phones, replica, sent, cutoff);
  } finally {
    settled.add(1);
  }
}

function pollResult(host, id, phones, replica, sent, cutoff) {
  const url = http.url`${host}/checks/${id}`;
  const interval = pollSeconds * 1000;
  let nextPoll = Date.now() + interval;
  while (nextPoll < cutoff) {
    const wait = nextPoll - Date.now();
    if (wait > 0) sleep(wait / 1000);
    const now = Date.now();
    if (now >= cutoff) return;
    nextPoll = now + interval;
    const response = request('GET', url, null, 200, get, {
      timeout: `${cutoff - now}ms`,
      tags: { name: 'GET /checks/{id}' },
    });
    if (!response) continue;
    const received = Date.now();
    if (received >= cutoff) return;
    const result = resultCounts(json(response), id, phones, offers);
    if (!result) {
      invalid.add(1);
      return;
    }
    if (result.counts.pending > 0) continue;
    for (const status of terminalStatuses) pairs[status].add(result.counts[status]);
    completed.add(1, { route: routes[replica] });
    toDone.add(received - sent);
    if (result.unexpected > 0) unexpected.add(result.unexpected);
    return;
  }
}

export function handleSummary(data) {
  const metrics = data.metrics;
  const count = key => metrics[key]?.values.count || 0;
  const seconds = (value, places = 3) => (value === undefined ? 'n/a' : (value / 1000).toFixed(places));
  const latency = key => {
    const values = metrics[key]?.values;
    return `p95_s=${seconds(values?.['p(95)'])} p99_s=${seconds(values?.['p(99)'])}`;
  };
  const rate = (n, total) => total ? `${(n * 100 / total).toFixed(2)}%` : 'n/a';
  const drop = count('dropped_iterations');
  const nStarted = count('checks_started');
  const interrupted = nStarted - count('checks_settled');
  const nAccepted = count('checks_accepted');
  const nDone = count('checks_done');
  const outstanding = nAccepted - nDone;
  const phoneCount = count('phones_accepted');
  const aToB = count('checks_done{route:a_to_b}');
  const bToA = count('checks_done{route:b_to_a}');
  const calls = count('post_calls') + count('get_calls');
  const serverErrors = count('post_5xx') + count('get_5xx');
  const incomplete = drop > 0 || interrupted > 0 || nStarted !== profile.planned;
  const rejected = failures.some(key => count(key) > 0);
  const measured = phoneCount / profile.duration;
  const passed = !rejected && !outstanding && aToB > 0 && bToA > 0 && (profile.name !== 'baseline' || measured >= 60);
  const outcome = incomplete ? 'insufficient_data' : (passed ? 'confirmed' : 'not_met');
  const lines = [
    `profile=${profile.name} outcome=${outcome} load_s=${profile.duration} drain_s=${drainSeconds} poll_s=${pollSeconds}`,
    `checks scheduled=${profile.planned} started=${nStarted} dropped_iterations=${drop} not_started=${profile.planned - nStarted} interrupted=${interrupted}`,
    `checks accepted=${nAccepted} without_202=${nStarted - nAccepted} done=${nDone} outstanding=${outstanding} a_to_b=${aToB} b_to_a=${bToA}`,
    `accepted_phones=${phoneCount} accepted_phones_per_s=${measured.toFixed(2)}`,
    `time_to_done ${latency('time_to_done')}`,
    `HTTP 5xx=${serverErrors}/${calls} http_5xx_rate=${rate(serverErrors, calls)}`,
    `invalid_responses=${count('invalid_responses')} unexpected_pairs=${count('unexpected_pairs')}`,
  ];
  for (const method of ['post', 'get']) {
    const total = count(`${method}_calls`);
    const rejected = count(`${method}_rejected`);
    const client = count(`${method}_4xx`);
    const server = count(`${method}_5xx`);
    const transport = count(`${method}_transport`);
    const ok = count(`${method}_ok`);
    const otherHTTP = rejected - client - server;
    const unobserved = total - ok - rejected - transport;
    lines.push(`${method.toUpperCase()} calls=${total} ${method === 'post' ? 202 : 200}=${ok} (${rate(ok, total)}) ` +
      `4xx=${client} (${rate(client, total)}) 5xx=${server} (${rate(server, total)}) ` +
      `other_http=${otherHTTP} (${rate(otherHTTP, total)}) transport=${transport} (${rate(transport, total)}) ` +
      `unobserved=${unobserved} ${latency(`${method}_duration`)}`);
  }
  const totalPairs = terminalStatuses.reduce((total, status) => total + count(`pairs_${status}`), 0);
  lines.push(`terminal_pairs=${totalPairs} ` + terminalStatuses.map(status => {
    const n = count(`pairs_${status}`);
    return `${status}=${n} (${rate(n, totalPairs)})`;
  }).join(' '));

  if (profile.name === 'stress') {
    for (const phase of profile.phases) {
      const tagged = metric => count(`${metric}{scenario:${phase.name}}`);
      const started = tagged('checks_started');
      const accepted = tagged('checks_accepted');
      const done = tagged('checks_done');
      lines.push(`${phase.name} target_post_per_s=${phase.rate} started=${started} accepted=${accepted} ` +
        `accepted_phones_per_s=${(accepted * profile.phoneCount / profile.seconds).toFixed(2)} done=${done} outstanding=${accepted - done}`);
    }
    const last = profile.phases[profile.phases.length - 1];
    const recovered = count(`checks_accepted{scenario:${last.name}}`) === last.rate * profile.seconds;
    lines.push(`recovery_acceptance=${recovered ? 'met' : 'not_met'} outstanding_after_drain=${outstanding} queue_status=requires_database_snapshot`);
  }
  return { stdout: `${lines.join('\n')}\n` };
}
