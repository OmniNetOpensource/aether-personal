// 本脚本运行在用户沙箱内，复用预装的 playwright-core 直连本地 Chrome CDP（127.0.0.1:9222），
// 为 computer_use 提供无 DOM 污染的交互元素快照（@ref）、导航、标签页切换、点击、批量填表与带域名校验的凭据代填能力。
'use strict';

const { chromium } = require('/opt/aether/node/node_modules/playwright-core');

const CDP_URL = 'http://127.0.0.1:9222';
const REF_SYMBOL_KEY = 'aether.browserRefs.v1';
const MAX_ELEMENTS = 250;
const MAX_PAGE_TEXT_CHARS = 3000;
const MAX_OPTIONS_PER_SELECT = 30;

// normalizeHost 去掉前导 www. 并统一小写，与后端 NormalizeCredentialSite 口径一致。
function normalizeHost(rawUrl) {
  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return '';
    }
    return parsed.hostname.toLowerCase().replace(/^www\./, '');
  } catch {
    return '';
  }
}

// hostMatchesSite 校验页面主机名是否为目标站点本身或其子域名，防止网页提示词注入诱导跨站填密码。
function hostMatchesSite(rawUrl, allowedSite) {
  const host = normalizeHost(rawUrl);
  const site = String(allowedSite || '').trim().toLowerCase().replace(/^www\./, '');
  if (!host || !site) return false;
  return host === site || host.endsWith('.' + site);
}

// listUserPages 过滤掉 DevTools 内部页面，返回当前 Chrome 上下文中的用户可见标签页列表。
function listUserPages(context) {
  return context.pages().filter((page) => {
    if (page.isClosed()) return false;
    const url = page.url();
    return !url.startsWith('devtools://') && !url.startsWith('chrome-untrusted://');
  });
}

// resolveActivePage 优先选中 Chrome 当前前台可见标签页（document.visibilityState === 'visible'），确保与实时桌面画面一致。
async function resolveActivePage(context) {
  const pages = listUserPages(context);
  if (pages.length === 0) {
    return await context.newPage();
  }
  for (let i = pages.length - 1; i >= 0; i--) {
    try {
      const visible = await pages[i].evaluate(() => document.visibilityState === 'visible');
      if (visible) return pages[i];
    } catch {
      // 忽略正在导航或已销毁的瞬态页面。
    }
  }
  return pages[pages.length - 1];
}

// safeTitle 安全读取标签页标题，导航瞬态失败时回退为空串。
async function safeTitle(page) {
  try {
    return (await page.title()) || '';
  } catch {
    return '';
  }
}

// formatTabsSummary 格式化所有打开标签页的紧凑列表，用 * 标注当前活跃页。
async function formatTabsSummary(context, activePage) {
  const pages = listUserPages(context);
  const lines = [];
  for (let i = 0; i < pages.length; i++) {
    const p = pages[i];
    const mark = p === activePage ? '*' : '';
    const title = (await safeTitle(p)).replace(/\s+/g, ' ').trim().slice(0, 80);
    lines.push(`  [${i}${mark}] ${title || '(untitled)'} — ${p.url()}`);
  }
  return lines.join('\n');
}

// waitForPageSettle 在导航或点击后短等页面文档加载与重绘稳定，避免刚点完就读到半截状态。
async function waitForPageSettle(page) {
  try {
    await page.waitForLoadState('domcontentloaded', { timeout: 6000 });
  } catch {
    // 非导航点击（如 SPA 局部弹窗）不触发加载事件，继续等待短暂渲染帧即可。
  }
  await page.waitForTimeout(350);
}

// collectFrameElements 在单个 frame 内递归遍历普通 DOM 与开放 Shadow DOM，登记可见交互元素到 Symbol.for 内存表（零 DOM 属性污染）。
async function collectFrameElements(frame, startIndex, maxRemaining, frameLabel) {
  return await frame.evaluate(
    ({ symKey, startIdx, limit, maxOpts, fLabel }) => {
      const INTERACTIVE_ROLES = new Set([
        'button',
        'link',
        'textbox',
        'searchbox',
        'combobox',
        'listbox',
        'option',
        'checkbox',
        'radio',
        'switch',
        'tab',
        'menuitem',
        'menuitemcheckbox',
        'menuitemradio',
        'spinbutton',
        'slider',
      ]);

      const clip = (str, maxLen) => {
        const clean = String(str || '').replace(/\s+/g, ' ').trim();
        return clean.length > maxLen ? clean.slice(0, maxLen) + '…' : clean;
      };

      const isVisible = (el) => {
        const rect = el.getBoundingClientRect();
        if (rect.width <= 0 || rect.height <= 0) return false;
        const style = window.getComputedStyle(el);
        if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') {
          return false;
        }
        return true;
      };

      const isInteractive = (el) => {
        const tag = el.tagName;
        if (tag === 'INPUT') return (el.type || 'text').toLowerCase() !== 'hidden';
        if (tag === 'TEXTAREA' || tag === 'SELECT' || tag === 'BUTTON' || tag === 'SUMMARY') {
          return true;
        }
        if (tag === 'A' && el.hasAttribute('href')) return true;
        if (el.isContentEditable) return true;
        const role = (el.getAttribute('role') || '').trim().toLowerCase();
        if (role && INTERACTIVE_ROLES.has(role)) return true;
        const tabIndexAttr = el.getAttribute('tabindex');
        if (tabIndexAttr !== null && Number(tabIndexAttr) >= 0) {
          if (el.querySelector('input,textarea,select,button,a[href]')) return false;
          return clip(el.innerText || el.getAttribute('aria-label') || '', 40).length > 0;
        }
        return false;
      };

      const getRole = (el) => {
        const explicit = (el.getAttribute('role') || '').trim().toLowerCase();
        if (explicit) return explicit;
        const tag = el.tagName;
        if (tag === 'A') return 'link';
        if (tag === 'BUTTON' || tag === 'SUMMARY') return 'button';
        if (tag === 'TEXTAREA') return 'textbox';
        if (tag === 'SELECT') return 'combobox';
        if (tag === 'INPUT') {
          const t = (el.type || 'text').toLowerCase();
          if (t === 'password') return 'password';
          if (t === 'checkbox') return 'checkbox';
          if (t === 'radio') return 'radio';
          if (t === 'submit' || t === 'button' || t === 'reset') return 'button';
          if (t === 'search') return 'searchbox';
          if (t === 'number') return 'spinbutton';
          return 'textbox';
        }
        if (el.isContentEditable) return 'textbox';
        return 'element';
      };

      const getAccessibleName = (el) => {
        const ariaLabel = el.getAttribute('aria-label');
        if (ariaLabel && ariaLabel.trim()) return clip(ariaLabel, 80);

        const labelledBy = el.getAttribute('aria-labelledby');
        if (labelledBy) {
          const parts = labelledBy
            .split(/\s+/)
            .map((id) => {
              const target = document.getElementById(id);
              return target ? target.textContent || '' : '';
            })
            .filter(Boolean);
          if (parts.length) return clip(parts.join(' '), 80);
        }

        if (el.id) {
          const label = document.querySelector(`label[for="${CSS.escape(el.id)}"]`);
          if (label && label.textContent) return clip(label.textContent, 80);
        }
        const parentLabel = el.closest('label');
        if (parentLabel) {
          const clone = parentLabel.cloneNode(true);
          clone.querySelectorAll('input,textarea,select,button').forEach((n) => n.remove());
          const labelText = clip(clone.textContent || '', 80);
          if (labelText) return labelText;
        }

        const placeholder = el.getAttribute('placeholder');
        if (placeholder && placeholder.trim()) return clip(placeholder, 80);

        const title = el.getAttribute('title');
        if (title && title.trim()) return clip(title, 80);

        if (el.tagName === 'INPUT' && (el.type === 'submit' || el.type === 'button') && el.value) {
          return clip(el.value, 80);
        }

        const text = clip(el.innerText || el.textContent || '', 80);
        if (text) return text;

        const img = el.querySelector('img[alt]');
        if (img) return clip(img.getAttribute('alt') || '', 80);

        const nameAttr = el.getAttribute('name');
        if (nameAttr && nameAttr.trim()) return clip(nameAttr, 60);
        return '';
      };

      const refMap = Object.create(null);
      const items = [];
      let truncated = 0;
      let nextIdx = startIdx;

      const walk = (root) => {
        const children = root.children || [];
        for (let i = 0; i < children.length; i++) {
          const el = children[i];
          if (isInteractive(el) && isVisible(el)) {
            if (items.length >= limit) {
              truncated++;
            } else {
              const ref = 'e' + nextIdx++;
              refMap[ref] = el;

              const role = getRole(el);
              const name = getAccessibleName(el);
              const rect = el.getBoundingClientRect();
              const inViewport =
                rect.bottom > 0 &&
                rect.right > 0 &&
                rect.top < window.innerHeight &&
                rect.left < window.innerWidth;

              const info = {
                ref,
                role,
                name,
                frame: fLabel,
                disabled: Boolean(el.disabled || el.getAttribute('aria-disabled') === 'true'),
                required: Boolean(el.required || el.getAttribute('aria-required') === 'true'),
                focused: document.activeElement === el,
                inViewport,
              };

              if (el.tagName === 'INPUT') {
                const t = (el.type || 'text').toLowerCase();
                info.inputType = t;
                if (t === 'password') {
                  // 绝不在快照中回显已输入密码框的明文。
                  if (el.value && el.value.length > 0) info.valueSet = true;
                } else if (t === 'checkbox' || t === 'radio') {
                  info.checked = Boolean(el.checked);
                } else if (t !== 'submit' && t !== 'button' && t !== 'reset') {
                  if (el.value) info.value = clip(el.value, 80);
                }
              } else if (el.tagName === 'TEXTAREA') {
                if (el.value) info.value = clip(el.value, 80);
              } else if (el.tagName === 'SELECT') {
                const selectedOpt = el.options[el.selectedIndex];
                if (selectedOpt) info.value = clip(selectedOpt.text || selectedOpt.value, 60);
                const opts = [];
                for (let j = 0; j < el.options.length && j < maxOpts; j++) {
                  const optText = clip(el.options[j].text || el.options[j].value, 40);
                  if (optText) opts.push(optText);
                }
                if (opts.length) info.options = opts;
              } else if (role === 'checkbox' || role === 'radio' || role === 'switch') {
                const checkedAttr = el.getAttribute('aria-checked');
                if (checkedAttr === 'true' || checkedAttr === 'false') {
                  info.checked = checkedAttr === 'true';
                }
              } else if (el.isContentEditable) {
                const val = clip(el.innerText || '', 80);
                if (val) info.value = val;
              }

              items.push(info);
            }
          }
          if (el.shadowRoot) {
            walk(el.shadowRoot);
          }
          walk(el);
        }
      };

      if (document.body) {
        walk(document.body);
      }

      globalThis[Symbol.for(symKey)] = refMap;
      return { items, nextIdx, truncated };
    },
    {
      symKey: REF_SYMBOL_KEY,
      startIdx: startIndex,
      limit: maxRemaining,
      maxOpts: MAX_OPTIONS_PER_SELECT,
      fLabel: frameLabel,
    },
  );
}

// captureSnapshot 汇总标签页、交互元素树与主文档正文摘要，并按需附带 JPEG 截图用于视觉混合感知。
async function captureSnapshot(context, page, includeScreenshot) {
  const frames = page.frames();
  const allItems = [];
  let nextIdx = 1;
  let totalTruncated = 0;

  for (let i = 0; i < frames.length; i++) {
    const frame = frames[i];
    if (frame.isDetached()) continue;
    const remaining = MAX_ELEMENTS - allItems.length;
    const frameLabel = i === 0 ? '' : `iframe#${i}`;
    try {
      const res = await collectFrameElements(frame, nextIdx, Math.max(0, remaining), frameLabel);
      allItems.push(...res.items);
      nextIdx = res.nextIdx;
      totalTruncated += res.truncated;
    } catch {
      // 跳过跨域未就绪或瞬态卸载的子 frame。
    }
  }

  let pageText = '';
  try {
    pageText = await page.evaluate((maxChars) => {
      const raw = (document.body && document.body.innerText) || '';
      const lines = raw
        .split('\n')
        .map((ln) => ln.replace(/\s+/g, ' ').trim())
        .filter(Boolean);
      const joined = lines.join('\n');
      return joined.length > maxChars ? joined.slice(0, maxChars) + '\n…[truncated]' : joined;
    }, MAX_PAGE_TEXT_CHARS);
  } catch {
    pageText = '';
  }

  const title = await safeTitle(page);
  const tabsSummary = await formatTabsSummary(context, page);
  const elemLines = allItems.map((item) => {
    const parts = [`[${item.ref}]`, item.role];
    if (item.name) parts.push(JSON.stringify(item.name));
    const attrs = [];
    if (item.frame) attrs.push(item.frame);
    if (item.value !== undefined) attrs.push(`value=${JSON.stringify(item.value)}`);
    if (item.valueSet) attrs.push('value=••••••');
    if (item.checked !== undefined) attrs.push(`checked=${item.checked}`);
    if (item.options && item.options.length) attrs.push(`options=[${item.options.join(' | ')}]`);
    if (item.required) attrs.push('required');
    if (item.disabled) attrs.push('disabled');
    if (item.focused) attrs.push('focused');
    if (!item.inViewport) attrs.push('offscreen');
    if (attrs.length) parts.push(`(${attrs.join(', ')})`);
    return parts.join(' ');
  });

  const sections = [
    `URL: ${page.url()}`,
    `Title: ${title || '(untitled)'}`,
    `Tabs:\n${tabsSummary}`,
    `Interactive elements (${allItems.length}${totalTruncated > 0 ? `, +${totalTruncated} truncated` : ''}):\n${
      elemLines.length ? elemLines.join('\n') : '(none found; try scrolling or screenshot)'
    }`,
  ];
  if (pageText) {
    sections.push(`Page text:\n${pageText}`);
  }

  const output = { ok: true, text: sections.join('\n\n') };
  if (includeScreenshot) {
    const buf = await page.screenshot({ type: 'jpeg', quality: 80 });
    output.screenshot_base64 = buf.toString('base64');
  }
  return output;
}

// findRefElement 在当前页面全部 frame 中查找指定 ref 对应的活跃 ElementHandle，失效时给出明确刷新提示。
async function findRefElement(page, ref) {
  const frames = page.frames();
  for (const frame of frames) {
    if (frame.isDetached()) continue;
    try {
      const handle = await frame.evaluateHandle(
        ({ symKey, targetRef }) => {
          const map = globalThis[Symbol.for(symKey)];
          const el = map && map[targetRef];
          return el && el.isConnected ? el : null;
        },
        { symKey: REF_SYMBOL_KEY, targetRef: ref },
      );
      const element = handle.asElement();
      if (element) {
        return { frame, element };
      }
      await handle.dispose();
    } catch {
      // 继续尝试下一个 frame。
    }
  }
  throw new Error(
    `Ref "${ref}" is not found or no longer attached to the DOM (the page may have navigated or re-rendered). Call browser_snapshot to refresh refs.`,
  );
}

// verifyCredentialTarget 对加密凭据代填强制核对主页面与所在 frame 域名及密码框类型，阻止跨站窃密与明文回显。
async function verifyCredentialTarget(page, frame, element, allowedSite, credField) {
  if (!hostMatchesSite(page.url(), allowedSite)) {
    throw new Error(
      `Refused to fill credential for "${allowedSite}": active page URL (${page.url()}) does not match the credential's domain.`,
    );
  }
  const frameUrl = frame.url();
  if (
    frameUrl &&
    frameUrl !== 'about:blank' &&
    frameUrl !== 'about:srcdoc' &&
    !hostMatchesSite(frameUrl, allowedSite)
  ) {
    throw new Error(
      `Refused to fill credential for "${allowedSite}": target iframe URL (${frameUrl}) does not match the credential's domain.`,
    );
  }
  if (credField === 'password') {
    const isPasswordInput = await element.evaluate(
      (el) => el.tagName === 'INPUT' && (el.type || '').toLowerCase() === 'password',
    );
    if (!isPasswordInput) {
      throw new Error(
        `Refused to fill password credential: target element is not a masked <input type="password"> field.`,
      );
    }
  }
}

// fillOneField 按目标 DOM 控件真实类型调用 Playwright 原生输入/选择/勾选 API，兼容中文、React/Vue 与 6 格验证码。
async function fillOneField(page, field) {
  const { frame, element } = await findRefElement(page, field.ref);
  try {
    if (field.credential_site) {
      await verifyCredentialTarget(page, frame, element, field.credential_site, field.credential_field);
    }
    await element.scrollIntoViewIfNeeded({ timeout: 5000 }).catch(() => {});

    const meta = await element.evaluate((el) => ({
      tag: el.tagName,
      inputType: el.tagName === 'INPUT' ? (el.type || 'text').toLowerCase() : '',
      role: (el.getAttribute('role') || '').trim().toLowerCase(),
      isContentEditable: Boolean(el.isContentEditable),
      ariaChecked: el.getAttribute('aria-checked'),
    }));

    const isCheckable =
      (meta.tag === 'INPUT' && (meta.inputType === 'checkbox' || meta.inputType === 'radio')) ||
      meta.role === 'checkbox' ||
      meta.role === 'radio' ||
      meta.role === 'switch';

    if (isCheckable) {
      let wantChecked = true;
      if (typeof field.checked === 'boolean') {
        wantChecked = field.checked;
      } else if (typeof field.value === 'string' && field.value !== '') {
        wantChecked = field.value.toLowerCase() !== 'false' && field.value !== '0';
      }
      if (meta.tag === 'INPUT') {
        await element.setChecked(wantChecked, { timeout: 8000 });
      } else if ((meta.ariaChecked === 'true') !== wantChecked) {
        await element.click({ timeout: 8000 });
      }
      return `${field.ref}: checked=${wantChecked}`;
    }

    if (meta.tag === 'SELECT') {
      const val = String(field.value ?? '');
      try {
        await element.selectOption({ label: val }, { timeout: 8000 });
      } catch {
        await element.selectOption({ value: val }, { timeout: 8000 });
      }
      return `${field.ref}: selected ${JSON.stringify(val)}`;
    }

    const textVal = field.credential_site ? String(field.secret_value ?? '') : String(field.value ?? '');
    if (field.slowly) {
      await element.click({ timeout: 8000 });
      await page.keyboard.press('Control+A').catch(() => {});
      await page.keyboard.press('Backspace').catch(() => {});
      await page.keyboard.type(textVal, { delay: 35 });
    } else if (meta.tag === 'INPUT' || meta.tag === 'TEXTAREA' || meta.isContentEditable) {
      await element.fill(textVal, { timeout: 10000 });
    } else {
      // 兼容非原生输入容器（例如自定义 combobox），先点击再走键盘键入。
      await element.click({ timeout: 8000 });
      if (textVal) {
        await page.keyboard.type(textVal, { delay: 25 });
      }
    }

    if (field.credential_site) {
      return `${field.ref}: filled credential ${field.credential_field} for ${field.credential_site}`;
    }
    return `${field.ref}: filled`;
  } finally {
    await element.dispose();
  }
}

// runAction 按动作类型分发到对应 CDP 流程，保证所有操作均在当前持久 Chrome 上下文中完成。
async function runAction(req) {
  const browser = await chromium.connectOverCDP(CDP_URL, { timeout: 15000 });
  try {
    const context = browser.contexts()[0];
    if (!context) {
      return { ok: false, error: 'Chrome has no active browser context.' };
    }

    let page = await resolveActivePage(context);

    switch (req.action) {
      case 'browser_snapshot': {
        await page.bringToFront().catch(() => {});
        return await captureSnapshot(context, page, Boolean(req.include_screenshot));
      }

      case 'browser_navigate': {
        const target = String(req.url || '').trim();
        await page.bringToFront().catch(() => {});
        if (target === 'back') {
          await page.goBack({ waitUntil: 'domcontentloaded', timeout: 25000 });
        } else if (target === 'forward') {
          await page.goForward({ waitUntil: 'domcontentloaded', timeout: 25000 });
        } else if (target === 'reload') {
          await page.reload({ waitUntil: 'domcontentloaded', timeout: 25000 });
        } else {
          await page.goto(target, { waitUntil: 'domcontentloaded', timeout: 30000 });
        }
        await waitForPageSettle(page);
        return await captureSnapshot(context, page, Boolean(req.include_screenshot));
      }

      case 'browser_tabs': {
        const tabAction = String(req.tab_action || 'list').trim().toLowerCase();
        if (tabAction === 'list') {
          const summary = await formatTabsSummary(context, page);
          return { ok: true, text: `Open tabs:\n${summary}` };
        }
        if (tabAction === 'new') {
          const newPage = await context.newPage();
          await newPage.bringToFront().catch(() => {});
          if (req.url && String(req.url).trim()) {
            await newPage.goto(String(req.url).trim(), { waitUntil: 'domcontentloaded', timeout: 30000 });
            await waitForPageSettle(newPage);
          }
          return await captureSnapshot(context, newPage, Boolean(req.include_screenshot));
        }
        const pages = listUserPages(context);
        const idx = typeof req.tab_index === 'number' ? req.tab_index : -1;
        if (tabAction === 'switch') {
          if (idx < 0 || idx >= pages.length) {
            return { ok: false, error: `tab_index ${idx} is out of range (0..${Math.max(0, pages.length - 1)}).` };
          }
          page = pages[idx];
          await page.bringToFront();
          await waitForPageSettle(page);
          return await captureSnapshot(context, page, Boolean(req.include_screenshot));
        }
        if (tabAction === 'close') {
          const targetPage = idx >= 0 && idx < pages.length ? pages[idx] : page;
          if (pages.length <= 1) {
            await targetPage.goto('about:blank');
          } else {
            await targetPage.close();
          }
          const active = await resolveActivePage(context);
          await active.bringToFront().catch(() => {});
          const summary = await formatTabsSummary(context, active);
          return { ok: true, text: `Closed tab. Open tabs:\n${summary}` };
        }
        return { ok: false, error: `unsupported tab_action: ${tabAction}` };
      }

      case 'browser_click': {
        await page.bringToFront().catch(() => {});
        const beforePages = listUserPages(context);
        const beforeUrl = page.url();
        const { element } = await findRefElement(page, req.ref);
        try {
          await element.scrollIntoViewIfNeeded({ timeout: 5000 }).catch(() => {});
          await element.click({ timeout: 10000 });
        } finally {
          await element.dispose();
        }
        await waitForPageSettle(page);

        const afterPages = listUserPages(context);
        const openedNew = afterPages.find((p) => !beforePages.includes(p));
        if (openedNew) {
          page = openedNew;
          await page.bringToFront().catch(() => {});
          await waitForPageSettle(page);
        }
        const title = await safeTitle(page);
        const notes = [`Clicked ${req.ref}.`];
        if (openedNew) notes.push(`Switched to newly opened tab: ${page.url()}`);
        else if (page.url() !== beforeUrl) notes.push(`Navigated to: ${page.url()}`);
        notes.push(`Active page: ${title || '(untitled)'} — ${page.url()}`);
        notes.push('Call browser_snapshot to inspect updated elements.');
        return { ok: true, text: notes.join('\n') };
      }

      case 'browser_fill_form': {
        await page.bringToFront().catch(() => {});
        const beforePages = listUserPages(context);
        const beforeUrl = page.url();
        const logs = [];
        for (const field of req.fields || []) {
          const msg = await fillOneField(page, field);
          logs.push(msg);
        }
        if (req.submit_ref) {
          const { element } = await findRefElement(page, req.submit_ref);
          try {
            await element.scrollIntoViewIfNeeded({ timeout: 5000 }).catch(() => {});
            await element.click({ timeout: 10000 });
          } finally {
            await element.dispose();
          }
          logs.push(`clicked submit ${req.submit_ref}`);
          await waitForPageSettle(page);
        } else if (req.press_enter) {
          await page.keyboard.press('Enter');
          logs.push('pressed Enter');
          await waitForPageSettle(page);
        }

        const afterPages = listUserPages(context);
        const openedNew = afterPages.find((p) => !beforePages.includes(p));
        if (openedNew) {
          page = openedNew;
          await page.bringToFront().catch(() => {});
          await waitForPageSettle(page);
        }
        const title = await safeTitle(page);
        const lines = [`Form actions completed:\n- ${logs.join('\n- ')}`];
        if (openedNew) lines.push(`Switched to newly opened tab: ${page.url()}`);
        else if (page.url() !== beforeUrl) lines.push(`Navigated to: ${page.url()}`);
        lines.push(`Active page: ${title || '(untitled)'} — ${page.url()}`);
        if (req.submit_ref || req.press_enter) {
          lines.push('Call browser_snapshot to inspect the page after submission.');
        }
        return { ok: true, text: lines.join('\n') };
      }

      default:
        return { ok: false, error: `unsupported browser action: ${req.action}` };
    }
  } finally {
    await browser.close().catch(() => {});
  }
}

async function main() {
  const raw = process.env.AETHER_BROWSER_REQ || '';
  if (!raw) {
    process.stdout.write(JSON.stringify({ ok: false, error: 'missing AETHER_BROWSER_REQ' }));
    return;
  }
  const req = JSON.parse(raw);
  const result = await runAction(req);
  process.stdout.write(JSON.stringify(result));
}

main()
  .then(() => process.exit(0))
  .catch((err) => {
    const message = err && err.message ? err.message : String(err);
    process.stdout.write(JSON.stringify({ ok: false, error: message }));
    process.exit(0);
  });
