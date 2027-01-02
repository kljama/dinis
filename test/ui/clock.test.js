// The clock and the language of the page are those that the test gives
'use strict';

const { open, ui } = require('./harness');

ui('clock: the page reads the time only from the test', async () => {
  const t = await open(); t.lastSeen = '2027-01-02T11:59:58Z'; await t.start();
  await t.go('hosts'); t.click('#hostsGrid > *'); await t.advance(80);
  const first = t.id('detailLastSeen').textContent;
  await t.advance(120e3);
  const later = t.id('detailLastSeen').textContent;
  return [first === 'Just now' && later === '2m ago', `${first}, then ${later}`];
});

ui('language: the numbers have the format of the language of the browser', async () => {
  const got = [];
  for (const locale of ['en-US', 'de-DE']) {
    const t = await open({ locale }); t.total = 1200; await t.start();
    got.push(t.id('kpiTotal').textContent);
  }
  return [got.join(' ') === '1,200 1.200', got.join(' ')];
});
