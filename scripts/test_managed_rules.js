#!/usr/bin/env node
'use strict';

// Requires Node.js >= 26. Uses documentation-only addresses and never fetches
// subscriptions or providers. --json exports the same fixtures for Go tests.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, '../assets/scripts/managed.js'), 'utf8');
const stunOption = '拦截常见STUN端口';
const httpDNSOption = '拦截应用HTTPDNS';
const telemetryOption = '拦截追踪与遥测';
const routes = [
  {
    name: 'CustomForeign', target: '默认代理',
    sets: [{ type: 'geosite', tag: 'overlap', url: 'https://example.com/foreign.list', format: 'text' }],
  },
  {
    name: 'CustomCN', target: '直连',
    sets: [{ type: 'geosite', tag: 'overlap', url: 'https://example.com/china.list', format: 'text', cn: true }],
  },
  {
    name: 'CustomSameURL', target: '默认代理',
    sets: [{ type: 'geosite', tag: 'same-url', url: 'https://example.com/foreign.list', format: 'text' }],
  },
  {
    name: 'CustomIP', target: '默认代理',
    sets: [{ type: 'geoip', tag: 'overlap', url: 'https://example.com/foreign.list', format: 'text' }],
  },
  {
    name: 'CustomReject', target: 'REJECT',
    sets: [{ type: 'geosite', tag: 'reject-test', url: 'https://example.com/reject.list', format: 'text' }],
  },
  {
    name: '自定义 & Foreign=组', target: '默认代理',
    sets: [{ type: 'geosite', tag: 'encoded-foreign', url: 'https://example.com/encoded-foreign.list', format: 'text' }],
  },
  {
    name: '自定义 & CN=组', target: '直连',
    sets: [{ type: 'geosite', tag: 'encoded-cn', url: 'https://example.com/encoded-cn.list', format: 'text', cn: true }],
  },
];

function generate(options = {}, customRoutes = []) {
  const context = vm.createContext({ bettboxRoutes: customRoutes });
  vm.runInContext(`${source}\nObject.assign(ruleOptionsEnable, ${JSON.stringify(options)});
    globalThis.generated = main({proxies: [{
      name: '美国 rules-fixture', type: 'socks5', server: '192.0.2.1', port: 1080, udp: true
    }]});
    globalThis.defaults = ${JSON.stringify(stunOption)} in ruleOptionsEnable
      ? ruleOptionsEnable[${JSON.stringify(stunOption)}] : null;
    globalThis.optionValues = Object.fromEntries(${JSON.stringify([stunOption, httpDNSOption, telemetryOption])}
      .map(name => [name, ruleOptionsEnable[name] ?? null]));`, context, { timeout: 5000 });
  return {
    config: JSON.parse(JSON.stringify(context.generated)),
    stunEnabled: context.defaults,
    options: JSON.parse(JSON.stringify(context.optionValues)),
  };
}

const scenarios = {
  default: generate(),
  minimal: generate({ '极简国内外分流模式': true }),
  'short-name-off': generate({ '保护局域网短主机名': false }),
  'adblock-off': generate({ AdBlock: false }),
  custom: generate({}, routes),
  privacy: generate({ [stunOption]: true }),
  'minimal-privacy': generate({ '极简国内外分流模式': true, [stunOption]: true }),
  'all-direct-services': generate({ PikPak: true, Spotify: true }),
  'telemetry-off': generate({ [telemetryOption]: false }),
  httpdns: generate({ [httpDNSOption]: true }),
  'httpdns-adblock-off': generate({ [httpDNSOption]: true, AdBlock: false }),
  'minimal-httpdns': generate({ '极简国内外分流模式': true, [httpDNSOption]: true }),
};

function providerFor(config, group, behavior = 'domain') {
  const rule = config.rules.find((line) => {
    const [type, provider, target] = line.split(',');
    return type === 'RULE-SET' && target === group
      && config['rule-providers'][provider]?.behavior === behavior;
  });
  assert.ok(rule, `missing ${behavior} rule for ${group}`);
  return rule.split(',')[1];
}

function policyFor(config, provider) {
  return Object.entries(config.dns['nameserver-policy'])
    .find(([key]) => key.startsWith('rule-set:') && key.slice(9).split(',').includes(provider));
}

function assertBefore(config, earlier, later) {
  const a = config.rules.indexOf(earlier);
  const b = config.rules.indexOf(later);
  assert.ok(a >= 0 && b >= 0 && a < b, `${earlier} must precede ${later}`);
}

function checkReferences(config) {
  const providers = config['rule-providers'];
  const groups = config['proxy-groups'];
  const targets = new Set(['DIRECT', 'REJECT', 'REJECT-DROP', 'PASS', 'PASS-RULE',
    ...config.proxies.map((proxy) => proxy.name), ...groups.map((group) => group.name)]);
  assert.equal(targets.size, 5 + config.proxies.length + groups.length, 'duplicate proxy/group name');
  for (const group of groups) {
    assert.ok(group.proxies.length > 0, `empty group ${group.name}`);
    for (const member of group.proxies) assert.ok(targets.has(member), `${group.name}: invalid member ${member}`);
  }
  for (const line of config.rules) {
    const items = line.split(',');
    const target = items[0] === 'RULE-SET' ? items[2] : items.at(-1);
    assert.ok(targets.has(target), `invalid target in ${line}`);
    if (items[0] === 'RULE-SET') assert.ok(providers[items[1]], `missing provider in ${line}`);
  }
  for (const key of [...Object.keys(config.dns['nameserver-policy']), ...config.dns['fake-ip-filter']]) {
    if (key.startsWith('rule-set:')) {
      for (const name of key.slice(9).split(',')) assert.equal(providers[name]?.behavior, 'domain', name);
    }
  }
  const paths = new Map();
  for (const [name, provider] of Object.entries(providers)) {
    assert.ok(provider.path, `missing cache path: ${name}`);
    const identity = JSON.stringify([provider.type, provider.url, provider.behavior, provider.format]);
    assert.ok(!paths.has(provider.path) || paths.get(provider.path) === identity, `cache path collision: ${provider.path}`);
    paths.set(provider.path, identity);
  }
}

function checkRouting(config, minimal = false) {
  const broad = 'RULE-SET,geolocation-cn,直连';
  const cnIP = 'RULE-SET,cn_ip,直连';
  const specificCN = 'RULE-SET,microsoft_cn,直连';
  const concreteCN = [
    'microsoft_cn', 'games_cn', 'games_download_cn', 'apple_cn', 'nvidia_cn', 'synology',
  ];
  for (const provider of concreteCN) {
    const rule = `RULE-SET,${provider},直连`;
    assertBefore(config, rule, broad);
  }
  for (const rule of config.rules) {
    const [type, provider, target] = rule.split(',');
    if (type !== 'RULE-SET') continue;
    const behavior = config['rule-providers'][provider]?.behavior;
    if (behavior === 'ipcidr' && provider !== 'cn_ip' && provider !== 'private_ip') {
      assertBefore(config, rule, cnIP);
    }
    // geolocation-!cn is the final foreign fallback and is intentionally
    // after the broad CN rule; it is not a service-domain rule.
    const serviceDomain = behavior === 'domain' &&
      (['AI', 'YouTube', 'FCM', 'Google', 'Telegram', 'GitHub', 'Microsoft', 'Apple',
        'Steam', 'TikTok', 'Twitter', 'Meta', 'Netflix', 'PikPak', 'Spotify', 'Crypto']
        .includes(target) || routes.some((route) => route.name === target));
    if (serviceDomain) assertBefore(config, rule, broad);
  }
  if (!minimal) {
    assertBefore(config, specificCN, 'RULE-SET,microsoft,Microsoft');
    assertBefore(config, 'RULE-SET,ai,AI', 'RULE-SET,microsoft,Microsoft');
    assertBefore(config, 'RULE-SET,youtube,YouTube', 'RULE-SET,google,Google');
    const keys = Object.keys(config.dns['nameserver-policy']);
    const dnsOrder = (provider) => keys.indexOf(policyFor(config, provider)?.[0]);
    assert.ok(dnsOrder('microsoft_cn') < dnsOrder('microsoft'), 'specific CN DNS must precede service DNS');
    assert.ok(dnsOrder('microsoft') < dnsOrder('geolocation-cn'), 'service DNS must precede broad CN DNS');
    assert.ok(dnsOrder('ai') < dnsOrder('microsoft'), 'AI DNS priority must agree with routing');
  }
}

function checkDNS(config, group, domestic) {
  const provider = providerFor(config, group);
  const policy = policyFor(config, provider);
  assert.ok(policy, `missing DNS policy for ${group}`);
  const endpoints = policy[1];
  assert.deepEqual(endpoints, domestic
    ? [`https://223.5.5.5/dns-query#${encodeURIComponent(group)}`, `https://doh.pub/dns-query#${encodeURIComponent(group)}`]
    : [`https://1.1.1.1/dns-query#${encodeURIComponent(group)}`, `https://8.8.8.8/dns-query#${encodeURIComponent(group)}`]);
}

function runAssertions() {
  for (const [name, { config }] of Object.entries(scenarios)) {
    checkReferences(config);
    checkRouting(config, name.startsWith('minimal'));
    assert.equal(config.rules.at(-1), 'MATCH,默认代理', `${name}: MATCH must be the final rule`);
    for (const resolver of [...config.dns['default-nameserver'], ...config.dns['proxy-server-nameserver']]) {
      assert.match(resolver, /^https:\/\/.+#DIRECT$/, 'node DNS/bootstrap must stay encrypted and independent of proxy');
    }
  }
  assert.equal(scenarios.default.stunEnabled, false, 'common STUN blocking must default off');
  assert.equal(scenarios.default.config.dns['nameserver-policy']['*'], 'rcode://name_error');
  assert.equal(scenarios['short-name-off'].config.dns['nameserver-policy']['*'], 'system');
  assert.equal(scenarios.default.config.dns['nameserver-policy']['rule-set:private'], 'system');
  assert.equal(scenarios.default.config.dns['nameserver-policy']['rule-set:httpdns_guard'], undefined);
  assert.equal(scenarios.default.options[httpDNSOption], false, 'HTTPDNS blocking must default off');
  assert.equal(scenarios.default.options[telemetryOption], true, 'telemetry blocking must default on');
  assert.ok(!scenarios['adblock-off'].config['proxy-groups'].some((group) => group.name === 'AdBlock'));
  assert.ok(!scenarios.minimal.config['proxy-groups'].some((group) => group.name === 'AI'));
  for (const group of ['AI', 'YouTube', 'Google', 'GitHub', 'Telegram']) checkDNS(scenarios.default.config, group, false);
  for (const group of ['FCM', 'Microsoft', 'Apple', 'Steam', 'PikPak', 'Spotify']) {
    checkDNS(scenarios['all-direct-services'].config, group, true);
  }
  const custom = scenarios.custom.config;
  checkDNS(custom, 'CustomForeign', false);
  checkDNS(custom, 'CustomCN', true);
  checkDNS(custom, '自定义 & Foreign=组', false);
  checkDNS(custom, '自定义 & CN=组', true);
  const foreign = providerFor(custom, 'CustomForeign');
  const domestic = providerFor(custom, 'CustomCN');
  const sameURL = providerFor(custom, 'CustomSameURL');
  const ip = providerFor(custom, 'CustomIP', 'ipcidr');
  assert.equal(foreign, sameURL, 'identical URL/format/behavior should reuse its provider');
  assert.notEqual(foreign, domestic, 'same tag must not merge different URLs');
  assert.notEqual(foreign, ip, 'same URL must not merge domain and IP providers');
  assert.notEqual(custom['rule-providers'][foreign].path, custom['rule-providers'][domestic].path);
  assert.notEqual(custom['rule-providers'][foreign].path, custom['rule-providers'][ip].path);
  const stunRule = 'AND,((NETWORK,UDP),(DST-PORT,3478/5349/19302-19309)),REJECT';
  const tcpStunRule = 'AND,((NETWORK,TCP),(DST-PORT,3478/5349)),REJECT';
  for (const name of ['privacy', 'minimal-privacy']) {
    const config = scenarios[name].config;
    for (const rule of [stunRule, tcpStunRule]) {
      assertBefore(config, 'RULE-SET,private_ip,DIRECT,no-resolve', rule);
      assertBefore(config, rule, 'RULE-SET,geolocation-cn,直连');
      const ads = config.rules.find((line) => line.startsWith('RULE-SET,') && line.split(',')[2] === 'AdBlock');
      if (ads) assertBefore(config, rule, ads);
    }
  }
  assert.ok(!scenarios.default.config.rules.includes(stunRule));
  assert.ok(!scenarios.default.config.rules.includes(tcpStunRule));
  for (const [name, suffix] of [['default', 'category-ads-and-telemetry'], ['telemetry-off', 'category-ads']]) {
    const config = scenarios[name].config;
    const provider = config['rule-providers'][providerFor(config, 'AdBlock')];
    assert.ok(provider.url.endsWith(`/geosite/${suffix}.mrs`), `${name}: wrong ad/telemetry source`);
    assert.equal(provider['path-in-bundle'], `geo/geosite/${suffix}.mrs`);
  }
  const httpDNSRule = 'RULE-SET,httpdns_guard,REJECT';
  assert.ok(!scenarios.default.config.rules.includes(httpDNSRule));
  for (const name of ['httpdns', 'httpdns-adblock-off', 'minimal-httpdns']) {
    const config = scenarios[name].config;
    assertBefore(config, 'RULE-SET,private_ip,DIRECT,no-resolve', httpDNSRule);
    assertBefore(config, httpDNSRule, 'RULE-SET,geolocation-cn,直连');
    const ads = config.rules.find((line) => line.startsWith('RULE-SET,') && line.split(',')[2] === 'AdBlock');
    if (ads) assertBefore(config, httpDNSRule, ads);
    assert.ok(config['rule-providers'].httpdns_guard.url.endsWith('/geosite/category-httpdns-cn.mrs'));
    assert.equal(config['rule-providers'].httpdns_guard['path-in-bundle'], 'geo/geosite/category-httpdns-cn.mrs');
    assert.ok(config.dns['fake-ip-filter'].includes('rule-set:httpdns_guard'));
    assert.equal(config.dns['nameserver-policy']['rule-set:httpdns_guard'], 'rcode://name_error');
  }
  assert.ok(!scenarios['httpdns-adblock-off'].config['proxy-groups'].some((group) => group.name === 'AdBlock'));
  console.log(`managed rules: PASS (${Object.keys(scenarios).length} generated scenarios)`);
}

if (process.argv.includes('--json')) process.stdout.write(JSON.stringify(scenarios));
else runAssertions();
