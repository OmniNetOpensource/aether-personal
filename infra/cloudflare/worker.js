// 本文件是 Cloudflare Worker 入口：将 /api/* 业务接口与公开协议/健康检查端点安全转发到后端源站，其余路径交给静态资源托管。

// protocolMethods 登记必须固定在根路径的健康检查与外部 OAuth 2.1 / MCP 协议端点及其允许的 HTTP 方法。
const protocolMethods = new Map([
  ['/healthz', 'GET'],
  ['/.well-known/oauth-protected-resource', 'GET, OPTIONS'],
  ['/.well-known/oauth-protected-resource/mcp/memory', 'GET, OPTIONS'],
  ['/.well-known/oauth-authorization-server', 'GET, OPTIONS'],
  ['/mcp/memory', 'GET, POST, DELETE'],
  ['/oauth/register', 'POST'],
  ['/oauth/token', 'POST'],
  ['/oauth/revoke', 'POST'],
]);

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const isApiRoute = url.pathname.startsWith('/api/');
    const protocolMethod = isApiRoute ? undefined : protocolMethods.get(url.pathname);
    if (!isApiRoute && !protocolMethod) {
      // 公开分享阅读页 /s/<token>、只读记忆查看页 /memories 与 OAuth 授权确认页 /oauth/authorize 复用 SPA 根外壳，缺失的静态资源路径仍原样返回 404。
      if (
        (url.pathname === '/memories' ||
          url.pathname === '/oauth/authorize' ||
          /^\/s\/[^/]+$/.test(url.pathname)) &&
        (request.method === 'GET' || request.method === 'HEAD')
      ) {
        return env.ASSETS.fetch(new Request(new URL('/', url.origin), request));
      }
      if (/^\/(api|admin|mcp|oauth|\.well-known)(\/|$)/.test(url.pathname)) {
        return new Response('Not found', { status: 404 });
      }
      return env.ASSETS.fetch(request);
    }
    if (protocolMethod && !protocolMethod.split(', ').includes(request.method)) {
      return new Response('Method not allowed', {
        status: 405,
        headers: { Allow: protocolMethod, 'Cache-Control': 'no-store' },
      });
    }

    let origin;
    try {
      origin = new URL(env.ORIGIN_URL);
    } catch {
      return new Response('Origin is not configured', { status: 503 });
    }
    const local = ['localhost', '127.0.0.1', '[::1]'].includes(origin.hostname);
    if (
      (origin.protocol !== 'https:' && !(local && origin.protocol === 'http:')) ||
      origin.username || origin.password || origin.pathname !== '/' ||
      origin.search || origin.hash || !env.ORIGIN_AUTH_SECRET ||
      origin.host === url.host
    ) {
      return new Response('Origin is not configured', { status: 503 });
    }

    origin.pathname = url.pathname;
    origin.search = url.search;
    const forwarded = new Request(origin, request);
    forwarded.headers.set('X-Aether-Origin-Key', env.ORIGIN_AUTH_SECRET);
    // 只信任 Cloudflare 提供的客户端地址，覆盖浏览器提交的同名头。
    forwarded.headers.delete('X-Aether-Client-IP');
    const clientIP = request.headers.get('CF-Connecting-IP');
    if (clientIP) forwarded.headers.set('X-Aether-Client-IP', clientIP);
    forwarded.headers.set('Cache-Control', 'no-store');
    try {
      const response = await fetch(forwarded, { redirect: 'manual' });
      if (response.status === 101) return response;
      if (response.status >= 300 && response.status < 400) {
        return new Response('Unexpected origin redirect', {
          status: 502, headers: { 'Cache-Control': 'no-store' },
        });
      }
      const headers = new Headers(response.headers);
      headers.set('Cache-Control', 'no-store');
      headers.set('X-Content-Type-Options', 'nosniff');
      return new Response(response.body, { status: response.status, headers });
    } catch {
      return new Response('Backend unavailable', {
        status: 502, headers: { 'Cache-Control': 'no-store' },
      });
    }
  },
};
