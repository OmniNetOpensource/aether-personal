// 本文件是 Cloudflare Worker 入口：鉴权并流式返回私有图片，将其他 /api/* 业务接口与健康检查端点安全转发到后端源站，其余路径交给静态资源托管。

// protocolMethods 登记必须固定在根路径的健康检查端点及其允许的 HTTP 方法。
const protocolMethods = new Map([
  ['/healthz', 'GET'],
]);

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const isApiRoute = url.pathname.startsWith('/api/');
    const protocolMethod = isApiRoute ? undefined : protocolMethods.get(url.pathname);
    if (!isApiRoute && !protocolMethod) {
      if (/^\/(api|admin)(\/|$)/.test(url.pathname)) {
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

    // 图片请求只允许同源 img 加载；内部授权路径不在公开的 /api/ 转发范围内。
    const isImage = url.pathname.startsWith('/api/images/');
    if (isImage) {
      if (request.method !== 'GET') {
        return new Response(null, { status: 405, headers: { Allow: 'GET', 'Cache-Control': 'no-store' } });
      }
      if (request.headers.get('Sec-Fetch-Site') !== 'same-origin' ||
          request.headers.get('Sec-Fetch-Dest') !== 'image') {
        return new Response(null, { status: 403, headers: { 'Cache-Control': 'no-store' } });
      }
      origin.pathname = url.pathname.replace('/api/images/', '/internal/images/');
    } else {
      origin.pathname = url.pathname;
      origin.search = url.search;
    }
    const forwarded = new Request(origin, request);
    forwarded.headers.set('X-Aether-Origin-Key', env.ORIGIN_AUTH_SECRET);
    // 只信任 Cloudflare 提供的客户端地址，覆盖浏览器提交的同名头。
    forwarded.headers.delete('X-Aether-Client-IP');
    const clientIP = request.headers.get('CF-Connecting-IP');
    if (clientIP) forwarded.headers.set('X-Aether-Client-IP', clientIP);
    forwarded.headers.set('Cache-Control', 'no-store');
    try {
      const response = await fetch(forwarded, { redirect: 'manual' });
      // 授权结果只供 Worker 使用，禁止把回源正文、重定向或对象元数据透传给浏览器。
      if (isImage) {
        const headers = new Headers({
          'Cache-Control': 'private, no-store',
          'Cross-Origin-Resource-Policy': 'same-origin',
          'X-Content-Type-Options': 'nosniff',
        });
        if (response.status !== 200) {
          const status = response.status >= 400 ? response.status : 502;
          return new Response(null, { status, headers });
        }
        const { key, mime_type } = await response.json();
        const object = await env.IMAGES.get(key);
        if (!object) return new Response(null, { status: 404, headers });
        headers.set('Content-Type', mime_type);
        return new Response(object.body, { headers });
      }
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
      return new Response(isImage ? null : 'Backend unavailable', {
        status: 502, headers: { 'Cache-Control': 'no-store' },
      });
    }
  },
};
