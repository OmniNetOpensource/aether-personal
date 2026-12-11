#!/usr/bin/env node
// Render a self-contained .slide HTML deck to vector PDF via system Google Chrome, failing on content overflow or page-count mismatch.
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { execFileSync } = require('node:child_process');
const { chromium } = require('/opt/aether/node/node_modules/playwright-core');

function parseArgs(argv) {
  const args = argv.slice(2);
  if (args.length < 2 || args.includes('--help') || args.includes('-h')) {
    console.error('Usage: render_slides.cjs <input.html> <output.pdf> [--width 1280] [--height 720] [--allow-overflow]');
    process.exit(1);
  }
  let width = 1280;
  let height = 720;
  let allowOverflow = false;
  const positional = [];
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--width') {
      width = Number(args[++i]);
    } else if (args[i] === '--height') {
      height = Number(args[++i]);
    } else if (args[i] === '--allow-overflow') {
      allowOverflow = true;
    } else {
      positional.push(args[i]);
    }
  }
  if (positional.length !== 2 || !Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) {
    console.error('Invalid arguments.');
    process.exit(1);
  }
  return { inputPath: path.resolve(positional[0]), outputPath: path.resolve(positional[1]), width, height, allowOverflow };
}

async function main() {
  const { inputPath, outputPath, width, height, allowOverflow } = parseArgs(process.argv);
  if (!fs.existsSync(inputPath)) {
    console.error(`Input HTML not found: ${inputPath}`);
    process.exit(1);
  }
  fs.mkdirSync(path.dirname(outputPath), { recursive: true });

  const browser = await chromium.launch({
    executablePath: '/usr/bin/google-chrome-stable',
    headless: true,
    args: ['--no-sandbox', '--disable-dev-shm-usage'],
  });

  try {
    const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: 2 });
    const runtimeErrors = [];
    page.on('pageerror', (err) => runtimeErrors.push(`pageerror: ${err.message}`));
    page.on('console', (msg) => {
      if (msg.type() === 'error') runtimeErrors.push(`console.error: ${msg.text()}`);
    });

    await page.goto(pathToFileURL(inputPath).href, { waitUntil: 'networkidle' });
    await page.evaluate(async () => {
      if (document.fonts && document.fonts.ready) await document.fonts.ready;
      await new Promise((resolve) => setTimeout(resolve, 250));
    });

    const inspection = await page.evaluate(({ expectedWidth, expectedHeight }) => {
      const slides = Array.from(document.querySelectorAll('.slide'));
      const issues = [];
      if (slides.length === 0) {
        issues.push('No .slide elements found. Wrap each slide in <section class="slide">.');
        return { slideCount: 0, issues };
      }

      const describe = (el) => {
        const tag = el.tagName.toLowerCase();
        const cls = typeof el.className === 'string' && el.className.trim() ? '.' + el.className.trim().split(/\s+/).slice(0, 2).join('.') : '';
        const text = (el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 60);
        return text ? `${tag}${cls} ("${text}")` : `${tag}${cls}`;
      };

      const hasDirectText = (el) =>
        Array.from(el.childNodes).some((node) => node.nodeType === Node.TEXT_NODE && node.textContent.trim().length > 0);

      slides.forEach((slide, idx) => {
        const slideNum = idx + 1;
        const slideRect = slide.getBoundingClientRect();
        if (Math.abs(slideRect.width - expectedWidth) > 2 || Math.abs(slideRect.height - expectedHeight) > 2) {
          issues.push(`Slide ${slideNum}: size ${Math.round(slideRect.width)}x${Math.round(slideRect.height)} != ${expectedWidth}x${expectedHeight}`);
        }
        if (slide.scrollHeight > slide.clientHeight + 2) {
          issues.push(`Slide ${slideNum}: vertical overflow on .slide (scrollHeight=${slide.scrollHeight} > clientHeight=${slide.clientHeight})`);
        }
        if (slide.scrollWidth > slide.clientWidth + 2) {
          issues.push(`Slide ${slideNum}: horizontal overflow on .slide (scrollWidth=${slide.scrollWidth} > clientWidth=${slide.clientWidth})`);
        }

        const imgs = Array.from(slide.querySelectorAll('img'));
        for (const img of imgs) {
          if (!img.complete || img.naturalWidth === 0) {
            issues.push(`Slide ${slideNum}: broken image (${img.getAttribute('src') || 'no src'})`);
          }
        }

        const nodes = Array.from(slide.querySelectorAll('*'));
        for (const el of nodes) {
          if (el.closest('[data-decorative="true"]') || el.closest('svg')) continue;
          const style = window.getComputedStyle(el);
          if (style.display === 'none' || style.visibility === 'hidden') continue;
          const rect = el.getBoundingClientRect();
          if (rect.width === 0 && rect.height === 0) continue;

          const clips = style.overflowY === 'hidden' || style.overflowY === 'auto' || style.overflowY === 'scroll' ||
                        style.overflowX === 'hidden' || style.overflowX === 'auto' || style.overflowX === 'scroll';
          if (clips && el.clientHeight > 0 && el.scrollHeight > el.clientHeight + 3) {
            issues.push(`Slide ${slideNum}: vertical content clipped inside ${describe(el)} (scrollHeight=${el.scrollHeight} > clientHeight=${el.clientHeight})`);
          }
          if (clips && el.clientWidth > 0 && el.scrollWidth > el.clientWidth + 3) {
            issues.push(`Slide ${slideNum}: horizontal content clipped inside ${describe(el)} (scrollWidth=${el.scrollWidth} > clientWidth=${el.clientWidth})`);
          }
          if (hasDirectText(el)) {
            if (rect.bottom > slideRect.bottom + 2 || rect.top < slideRect.top - 2 || rect.right > slideRect.right + 2 || rect.left < slideRect.left - 2) {
              issues.push(`Slide ${slideNum}: text outside slide bounds at ${describe(el)}`);
            }
          }
        }
      });

      return { slideCount: slides.length, issues };
    }, { expectedWidth: width, expectedHeight: height });

    const allIssues = [...runtimeErrors, ...inspection.issues];
    if (allIssues.length > 0) {
      console.error('Layout/render issues detected:');
      for (const issue of allIssues.slice(0, 30)) {
        console.error(`  - ${issue}`);
      }
      if (allIssues.length > 30) {
        console.error(`  ... and ${allIssues.length - 30} more issues`);
      }
      if (!allowOverflow) {
        process.exit(2);
      }
    }

    await page.pdf({
      path: outputPath,
      width: `${width}px`,
      height: `${height}px`,
      printBackground: true,
      preferCSSPageSize: true,
      margin: { top: '0px', right: '0px', bottom: '0px', left: '0px' },
    });

    const infoOut = execFileSync('pdfinfo', [outputPath], { encoding: 'utf8' });
    const match = infoOut.match(/^Pages:\s+(\d+)/m);
    const pdfPages = match ? Number(match[1]) : 0;
    if (pdfPages !== inspection.slideCount) {
      console.error(`PDF page count mismatch: expected ${inspection.slideCount} slides, got ${pdfPages} PDF pages (check @page size or trailing page break).`);
      process.exit(3);
    }

    console.log(JSON.stringify({ ok: true, slides: inspection.slideCount, pdfPages, output: outputPath }));
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
