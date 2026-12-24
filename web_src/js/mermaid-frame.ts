import mermaid from 'mermaid';
import {errorMessage} from './modules/errors.ts';
import {addDelegatedEventListener, createElementFromHTML, isPlainClick} from './utils/dom.ts';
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
    if ((e.target as Element).closest('div, p, a, span, button, input, text')) return;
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

async function render() {
  try {
    mermaid.initialize({
      startOnLoad: false,
      theme: document.body.getAttribute('data-is-dark') === 'true' ? 'dark' : 'neutral', // TODO: maybe it should use "darkMode" to adopt more user-specified theme instead of just "dark" or "neutral"
      look: 'neo',
      themeVariables: {dropShadow: 'none', useGradient: false}, // hide ugly shadows and gradients from neo
      themeCSS: '[filter] { filter: none; }', // sequence diagrams hardcode the neo drop shadow as an attribute
      securityLevel: 'strict',
      suppressErrorRendering: true,
    });
    const {svg} = await mermaid.render('mermaid', document.body.getAttribute('data-source')!);
    const svgNode = createElementFromHTML<SVGSVGElement>(svg);
    document.body.replaceChildren(svgNode);
    initViewController(svgNode);
    const {width, height} = svgNode.viewBox.baseVal;
    sendMessage({type: 'rendered', width, height, isFluid: svgNode.getAttribute('width') === '100%'});
  } catch (err) {
    sendMessage({type: 'error', message: errorMessage(err)});
  }
}

addDelegatedEventListener(document, 'click', 'a', openLink);
addDelegatedEventListener(document, 'auxclick', 'a', openLink);
render();
