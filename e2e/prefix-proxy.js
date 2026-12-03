// A stand-in for the Burrow portal, for 04-prefix.spec.js: the web UI that
// listens on <target port> is served under <prefix>/, with the prefix
// stripped and nothing else changed (no rewriting of pages, headers or
// redirects), exactly as the portal mounts an app. Of the portal's own
// addresses it answers the two the app's title bar uses (GET /api/session,
// with a made-up session in the portal's shape, and POST /api/auth/logout)
// and has a page at /. Anything else outside the prefix is a 404 that says
// so, which is how the spec catches a request that forgot it lives under a
// prefix.
//
//   node prefix-proxy.js <port> <target port> <prefix>
import http from 'node:http';

const [port, target, prefix] = [Number(process.argv[2]), Number(process.argv[3]), process.argv[4] || '/tracker'];

const ICON = "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 16 16'><rect width='16' height='16' rx='3' fill='#c8324b'/></svg>";
// What the portal's GET /api/session says once someone is logged in
// (burrow/docs/design.md): the user the tracker under test takes every
// request to be from (-dev-user Alex, the first user of the scratch
// database's Core schema), as the portal has them.
const session = () => ({
  user: { id: 1, name: 'Alex', color: null, is_admin: true },
  users: [], first_user: false,
  apps: [
    { name: prefix.slice(1), title: 'Tracker', description: 'Where everyone is', href: `${prefix}/`, icon: ICON, up: true, version: '0.2.0' },
    { name: 'squirrel', title: 'Squirrel', description: 'Personal finance', href: '/squirrel/', icon: ICON, up: false, version: '' },
  ],
  burrow: { version: '0.5.0', date: '2026-12-02', build: 'e2e' },
});

http.createServer((req, res) => {
  if (req.url === '/ZZPING') { res.writeHead(200); res.end('ok'); return; }
  if (req.url === '/api/session' && req.method === 'GET') { res.writeHead(200, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(session())); return; }
  if (req.url === '/api/auth/logout' && req.method === 'POST') { res.writeHead(204); res.end(); return; }
  if (req.url.split('?')[0] === '/') { res.writeHead(200, { 'Content-Type': 'text/html' }); res.end('<!doctype html><title>Burrow</title><h1 id="portal">The portal</h1>'); return; }
  if (req.url === prefix) { res.writeHead(308, { Location: `${prefix}/` }); res.end(); return; }
  if (!req.url.startsWith(`${prefix}/`)) {
    res.writeHead(404, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ error: `outside ${prefix}/: ${req.url}` }));
    return;
  }
  const upstream = http.request({
    host: '127.0.0.1', port: target, method: req.method, path: req.url.slice(prefix.length),
    headers: { ...req.headers, 'x-forwarded-prefix': prefix },
  }, (up) => {
    res.writeHead(up.statusCode, up.headers);
    up.pipe(res);
  });
  upstream.on('error', (e) => { res.writeHead(502); res.end(String(e)); });
  req.pipe(upstream);
}).listen(port, '127.0.0.1');
