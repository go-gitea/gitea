import mermaid from 'mermaid';
import elkLayouts from '@mermaid-js/layout-elk';
import gridLayouts from '@mermaid-js/layout-grid';
import {handDrawnLoader} from '@mermaid-js/plugin-hand-drawn/loader';
import {htmlLabels} from '@mermaid-js/plugin-html-labels';
import {errorMessage} from './modules/errors.ts';
import {addDelegatedEventListener, createElementFromHTML, isPlainClick} from './utils/dom.ts';
import type {ExtensionPlugin} from 'mermaid';
import type {MermaidFrameMessage} from './markup/mermaid.ts';

function sendMessage(message: MermaidFrameMessage) {
  window.parent.postMessage(message, '*');
}

function initViewController(dragElement: SVGSVGElement) {
  let scale = 1, left = 0, top = 0, lastPageX = 0, lastPageY = 0;
  let dragPointerId: number | null = null;
  const applyTransform = () => {
    dragElement.style.transform = `translate(${left}px, ${top}px) scale(${scale})`;
    dragElement.style.touchAction = scale === 1 ? '' : 'none'; // touch scrolls the page until zoomed, then pans the diagram
  };

  window.addEventListener('message', (e) => {
    if (e.source !== window.parent) return;
    switch (e.data) {
      case 'zoom-in':
        scale *= 1.2;
        break;
      case 'zoom-out':
        scale /= 1.2;
        break;
      case 'reset':
        scale = 1;
        left = top = 0;
        break;
    }
    applyTransform();
  });

  dragElement.addEventListener('pointerdown', (e) => {
    if (dragPointerId !== null || !isPlainClick(e) || (e.pointerType !== 'mouse' && scale === 1)) return;
    // don't start the drag if the click is on an interactive element (e.g.: link, button) or text element
    if ((e.target as Element).closest('foreignObject, a, text')) return;
    e.preventDefault(); // prevent text selection while dragging
    dragPointerId = e.pointerId;
    dragElement.setPointerCapture(e.pointerId);
    lastPageX = e.pageX;
    lastPageY = e.pageY;
    dragElement.style.cursor = 'grabbing';
  });

  dragElement.addEventListener('pointermove', (e) => {
    if (e.pointerId !== dragPointerId) return;
    left += e.pageX - lastPageX;
    top += e.pageY - lastPageY;
    lastPageX = e.pageX;
    lastPageY = e.pageY;
    applyTransform();
  });

  const endDrag = (e: PointerEvent) => {
    if (e.pointerId !== dragPointerId) return;
    dragPointerId = null;
    dragElement.style.removeProperty('cursor');
  };
  dragElement.addEventListener('pointerup', endDrag);
  dragElement.addEventListener('pointercancel', endDrag);
}

function openLink(link: Element, e: MouseEvent) {
  if (e.button > 1) return;
  e.preventDefault();
  const href = link.getAttribute('href') ?? link.getAttribute('xlink:href');
  if (href) sendMessage({type: 'open-link', href, target: isPlainClick(e) ? link.getAttribute('target') : '_blank'});
}

async function createMathPlugin(): Promise<ExtensionPlugin> {
  const {default: katex} = await import('katex');

  const createMath = (source: string, fontSize: number | string) => {
    const html = katex.renderToString(source, {output: 'mathml', displayMode: true, maxSize: 25, throwOnError: false}); // the frame's csp blocks the css and fonts of html output
    const el = createElementFromHTML(html).querySelector('math');
    if (el) el.style.cssText = `width: max-content; font: ${fontSize}px "STIX Two Math", "Cambria Math", math`;
    return el;
  };

  return {
    id: 'katex-math',
    inline: [{
      open: '$$',
      close: '$$',
      box(source, {font, metrics}) {
        const el = createMath(source, font.size);
        if (!el) return undefined; // invalid tex is shown as text
        document.body.append(el);
        const {width, height} = el.getBoundingClientRect();
        el.remove();
        return {
          width, height,
          baseline: metrics.ascent + (height - metrics.lineHeight) / 2,
          node: {tag: 'rect', attrs: {class: 'mermaid-math', width, height, 'font-size': font.size}, children: [{tag: 'desc', children: [source]}]},
        };
      },
    }],
    // mermaid's own output can not contain mathml
    afterMount(root) {
      for (const rect of root.querySelectorAll('rect.mermaid-math')) {
        const foreignObject = document.createElementNS('http://www.w3.org/2000/svg', 'foreignObject');
        foreignObject.setAttribute('width', rect.getAttribute('width')!);
        foreignObject.setAttribute('height', rect.getAttribute('height')!);
        foreignObject.style.overflow = 'visible';
        foreignObject.style.color = getComputedStyle(rect).fill;
        foreignObject.append(createMath(rect.textContent, rect.getAttribute('font-size')!)!);
        rect.replaceWith(foreignObject);
      }
    },
  };
}

async function render() {
  try {
    const source = document.body.getAttribute('data-source')!;
    await mermaid.registerPlugins([htmlLabels, handDrawnLoader, elkLayouts, gridLayouts]);
    if (source.includes('$$')) await mermaid.registerPlugins([await createMathPlugin()]);
    mermaid.initialize({
      startOnLoad: false,
      theme: document.body.getAttribute('data-is-dark') === 'true' ? 'classic-dark' : 'neutral', // TODO: maybe it should use "darkMode" to adopt more user-specified theme instead of just "classic-dark" or "neutral"
      securityLevel: 'strict',
      suppressErrorRendering: true,
      gantt: {useWidth: document.documentElement.clientWidth},
    });
    const {svg, width, height, bindFunctions} = await mermaid.render('mermaid', source);
    const svgNode = createElementFromHTML<SVGSVGElement>(svg);
    document.body.replaceChildren(svgNode);
    bindFunctions!(svgNode); // replaces placeholders with html labels and math
    initViewController(svgNode);
    sendMessage({type: 'rendered', width, height, isFluid: svgNode.getAttribute('width') === '100%'});
  } catch (err) {
    sendMessage({type: 'error', message: errorMessage(err)});
  }
}

addDelegatedEventListener(document, 'click', 'a', openLink);
addDelegatedEventListener(document, 'auxclick', 'a', openLink);
render();
