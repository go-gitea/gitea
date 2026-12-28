import katex from 'katex';
import {createElementFromHTML} from '../utils/dom.ts';
import type {ExtensionPlugin} from 'mermaid';

function createMath(source: string, fontSize: number | string) {
  const html = katex.renderToString(source, {output: 'mathml', displayMode: true, maxSize: 25, throwOnError: false}); // the frame's csp blocks the css and fonts of html output
  const el = createElementFromHTML(html).querySelector('math');
  if (el) el.style.cssText = `width: max-content; font: ${fontSize}px "STIX Two Math", "Cambria Math", math`;
  return el;
}

export const mermaidMath: ExtensionPlugin = {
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
