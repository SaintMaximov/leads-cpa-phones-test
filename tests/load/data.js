export const terminalStatuses = ['new', 'duplicate', 'limit', 'error'];

export function phonesFor(iteration, count, excludeUnknown) {
  const start = iteration * count;
  const suffixCount = excludeUnknown ? 9 : 10;
  return Array.from({ length: count }, (_, i) => {
    const index = start + i;
    return `700${String(Math.floor(index / suffixCount)).padStart(7, '0')}${index % suffixCount}`;
  });
}

// Model the standard simulator and seed data, not the live quota counters.
export function prepareOffers({ name, offers }) {
  const advertisers = offers.map(offer => Math.floor(offer / 100));
  return offers.map((offer, i) => {
    const advertiser = advertisers[i];
    const tier = advertiser % 10;
    return {
      offer,
      first: advertisers.indexOf(advertiser),
      // Mixed sends 5 requests/s, 900 total. Advertiser 2 allows 10/s and 1000/hour.
      mayExhaust: tier !== 0 && tier !== 7 && !(name === 'mixed' && advertiser === 2),
      // Advertiser 3 exceeds the mock-call timeout; 4 is unavailable; 5 returns 429.
      refusal: advertiser === 5 ? 'limit' : (advertiser === 3 || advertiser === 4 ? 'error' : null),
      duplicate: advertiser === 1 ? '25' : (advertiser === 2 ? '78' : '024'),
    };
  });
}

function expectedResult(spec, suffix, status) {
  if (status === 'limit' && spec.mayExhaust) return true;
  if (spec.refusal) return status === spec.refusal;
  if (suffix === '9') return status === 'error';
  return status === (spec.duplicate.includes(suffix) ? 'duplicate' : 'new');
}

export function resultCounts(body, id, phones, offers) {
  if (body?.id !== id) return null;
  const { status, results } = body;
  if (status !== 'done' && status !== 'processing') return null;
  if (!Array.isArray(results) || results.length !== phones.length * offers.length) return null;

  const counts = { pending: 0, new: 0, duplicate: 0, limit: 0, error: 0 };
  let unexpected = 0;
  for (let i = 0; i < phones.length; i++) {
    const phone = phones[i];
    const suffix = phone[phone.length - 1];
    const offset = i * offers.length;
    for (let j = 0; j < offers.length; j++) {
      const spec = offers[j];
      const pair = results[offset + j];
      if (pair?.phone !== phone || pair.offer !== spec.offer) return null;
      if (typeof pair.status !== 'string' || !Object.hasOwn(counts, pair.status)) return null;
      if (pair.status !== results[offset + spec.first].status) return null;
      counts[pair.status]++;
      if (status === 'done' && !expectedResult(spec, suffix, pair.status)) unexpected++;
    }
  }
  if ((status === 'processing') !== (counts.pending > 0)) {
    return null;
  }
  return { counts, unexpected };
}
