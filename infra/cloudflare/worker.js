// 本文件是 Cloudflare Worker 入口：将 /api/* 业务接口与健康检查端点安全转发到后端源站，用源站授权结果流式读取私有附件，其余路径交给静态资源托管。

// protocolMethods 登记必须固定在根路径的健康检查端点及其允许的 HTTP 方法。
const protocolMethods = new Map([
  ['/healthz', 'GET'],
]);

// 只消费 Go 核准的对象键与响应头，不暴露私桶签名或允许客户端指定读取的桶；视频请求支持单段字节范围传输。
async function serveMedia(response, request, env, isVideo) {
  const { key, contentType, disposition } = await response.json();
  const headers = new Headers({
    'Cache-Control': 'private, no-store',
    'Cross-Origin-Resource-Policy': 'same-origin',
    'X-Content-Type-Options': 'nosniff',
    'Content-Type': contentType,
  });
  if (disposition) headers.set('Content-Disposition', disposition);
  if (!isVideo) {
    const object = await env.MEDIA.get(key);
    if (!object) return new Response(null, { status: 404, headers });
    headers.set('Content-Length', String(object.size));
    return new Response(object.body, { headers });
  }

  headers.set('Accept-Ranges', 'bytes');
  const rawRange = (request.headers.get('Range') || '').trim();
  const hasSingleRange = !request.headers.has('If-Range') && rawRange.startsWith('bytes=') && !rawRange.includes(',');
  let object;
  try {
    object = await env.MEDIA.get(key, hasSingleRange ? { range: request.headers } : undefined);
  } catch (error) {
    // R2 对越界或无法满足的字节范围返回错误码 10039，按 RFC 9110 返回 404 或带总长的 416。
    if (error instanceof Error && error.message.includes('(10039)')) {
      const head = await env.MEDIA.head(key);
      if (!head) return new Response(null, { status: 404, headers });
      headers.set('Content-Range', `bytes */${head.size}`);
      return new Response(null, { status: 416, headers });
    }
    throw error;
  }
  if (!object) return new Response(null, { status: 404, headers });

  if (hasSingleRange && object.range) {
    const size = object.size;
    let offset = 0;
    let length = size;
    if ('suffix' in object.range && object.range.suffix !== undefined) {
      length = Math.min(object.range.suffix, size);
      offset = size - length;
    } else {
      offset = object.range.offset ?? 0;
      length = object.range.length ?? Math.max(0, size - offset);
    }
    headers.set('Content-Range', `bytes ${offset}-${offset + length - 1}/${size}`);
    headers.set('Content-Length', String(length));
    return new Response(object.body, { status: 206, headers });
  }
  headers.set('Content-Length', String(object.size));
  return new Response(object.body, { headers });
}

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

    // 预览只允许同源图片或视频请求。下载另走站内显式操作，由源站强制 attachment。
    const isVideo = url.pathname === '/api/media/video';
    const media = url.pathname === '/api/media/image' || isVideo || url.pathname === '/api/media/download';
    const dest = request.headers.get('Sec-Fetch-Dest');
    if (
      media &&
      (request.method !== 'GET' ||
        request.headers.get('Sec-Fetch-Site') !== 'same-origin' ||
        (url.pathname === '/api/media/image' && dest !== 'image') ||
        (isVideo && dest !== 'video'))
    ) {
      return new Response('Forbidden', { status: 403, headers: { 'Cache-Control': 'no-store' } });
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
    if (isVideo) {
      forwarded.headers.delete('Range');
      forwarded.headers.delete('If-Range');
    }
    try {
      const response = await fetch(forwarded, { redirect: 'manual' });
      if (media && response.ok) return await serveMedia(response, request, env, isVideo);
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
