export const drainSeconds = 20;
export const pollSeconds = 1;

const baselineOffers = [1001, 1002, 2001, 2002, 3001];
const offersEndingIn = (count, digit) => Array.from({ length: count }, (_, i) => (i + 1) * 100 + digit);
const profiles = {
  baseline:    { phoneCount: 100,   offers: baselineOffers, seconds: 120, rates: [3], pollBudget: 3 },
  mixed:       { phoneCount: 100,   offers: [...offersEndingIn(10, 1), ...offersEndingIn(10, 2)], seconds: 180, rates: [5], pollBudget: 20 },
  'max-offers': { phoneCount: 200,   offers: [...offersEndingIn(30, 1), ...offersEndingIn(20, 2)], seconds: 180, rates: [3], pollBudget: 20 },
  'high-rps':   { phoneCount: 10,    offers: baselineOffers, seconds: 60, rates: [100], pollBudget: 3 },
  'large-batch': { phoneCount: 10000, offers: [1001], seconds: 60, rates: [1], pollBudget: 20 },
  stress:       { phoneCount: 1000,  offers: [...baselineOffers, 1003, 201, 202, 203, 1201], seconds: 30, rates: [1, 2, 5, 10, 20, 1], pollBudget: 12 },
};

export function loadProfile(name) {
  if (!Object.hasOwn(profiles, name)) {
    throw new Error('Unknown load profile. Expected baseline, mixed, max-offers, high-rps, large-batch, or stress.');
  }
  const profile = profiles[name];
  let planned = 0;
  const phases = profile.rates.map((rate, index) => {
    const phase = {
      name: `step_${index + 1}`,
      rate,
      start: index * profile.seconds,
      offset: planned,
    };
    planned += rate * profile.seconds;
    return phase;
  });
  return { ...profile, name, phases, planned, duration: profile.seconds * phases.length };
}

export function scenarioOptions(profile) {
  return Object.fromEntries(profile.phases.map(phase => [phase.name, {
    executor: 'constant-arrival-rate',
    rate: phase.rate,
    timeUnit: '1s',
    startTime: `${phase.start}s`,
    duration: `${profile.seconds}s`,
    gracefulStop: `${drainSeconds}s`,
    preAllocatedVUs: phase.rate * profile.pollBudget,
    // Each overlapping step gets its own VU budget for POST and subsequent polling.
    maxVUs: phase.rate * (10 + drainSeconds),
  }]));
}
