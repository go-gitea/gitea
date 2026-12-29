import {isDarkTheme} from '../utils.ts';
import {displayError} from './common.ts';
import {navigateToIframeLink} from './render-iframe.ts';
import {createElementFromAttrs, createElementFromHTML, queryElems} from '../utils/dom.ts';
import {html, htmlRaw} from '../utils/html.ts';
import {svg} from '../svg.ts';

const {mermaidFrameUri, mermaidMaxSourceCharacters} = window.config;

export type MermaidFrameMessage =
  {type: 'rendered', width: number, height: number, isFluid: boolean} |
  {type: 'error', message: string} |
  {type: 'open-link', href: string, target: string | null};

function renderMermaid(source: string, target: Element) {
  const viewController = createElementFromHTML(html`
    <div class="view-controller auto-hide-control flex-text-block">
      <button type="button" class="ui tiny icon button" data-control-action="zoom-in">${htmlRaw(svg('octicon-zoom-in', 12))}</button>
      <button type="button" class="ui tiny icon button" data-control-action="reset">${htmlRaw(svg('octicon-sync', 12))}</button>
      <button type="button" class="ui tiny icon button" data-control-action="zoom-out">${htmlRaw(svg('octicon-zoom-out', 12))}</button>
    </div>
  `);

  // the sandbox gives the frame an opaque origin, so diagram content can neither reach the page nor act as the user
  const iframe = createElementFromAttrs<HTMLIFrameElement>('iframe', {class: 'markup-content-iframe', sandbox: 'allow-scripts'});
  iframe.style.height = '0';
  iframe.srcdoc = html`
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src *; style-src 'unsafe-inline'; img-src ${window.location.origin} data:">
    <style>
      body { margin: 0; overflow: hidden; }
      #mermaid { display: block; margin: 0 auto; }
      math { width: max-content; font-family: ${htmlRaw(getComputedStyle(document.documentElement).getPropertyValue('--fonts-math'))}; font-size-adjust: ex-height 0.52; }
    </style>
    <body data-source="${source}" data-is-dark="${isDarkTheme()}"><script type="module" src="${mermaidFrameUri}"></script></body>
  `;
  const container = createElementFromAttrs('div', {class: 'mermaid-block tw-invisible'}, iframe, viewController);

  for (const button of viewController.querySelectorAll('[data-control-action]')) {
    button.addEventListener('click', () => iframe.contentWindow!.postMessage(button.getAttribute('data-control-action'), '*'));
  }

  window.addEventListener('message', (e: MessageEvent<MermaidFrameMessage>) => {
    if (!e.source || e.source !== iframe.contentWindow) return;
    if (e.data.type === 'open-link') {
      if (navigator.userActivation.isActive) navigateToIframeLink(e.data.href, e.data.target);
    } else if (e.data.type === 'error') {
      container.remove();
      displayError(target, new Error(e.data.message));
    } else if (e.data.type === 'rendered') {
      const {width, height, isFluid} = e.data;
      iframe.style.height = `${Math.ceil(height)}px`;
      iframe.style.minHeight = '85px'; // keeps the buttons from overlapping
      if (isFluid) { // svg shrinks to the iframe width, so the height must follow its aspect ratio
        iframe.style.aspectRatio = `${width} / ${height}`;
        iframe.style.maxHeight = iframe.style.height;
        iframe.style.height = 'auto';
      }
      target.remove();
      container.classList.remove('tw-invisible');
    }
  });

  target.after(container);
}

export function initMarkupCodeMermaid(elMarkup: HTMLElement): void {
  // .markup code.language-mermaid
  const attrMermaidRendered = 'data-markup-mermaid-rendered';
  for (const elCodeBlock of queryElems(elMarkup, 'pre.code-block code.language-mermaid')) {
    const parentContainer = elCodeBlock.closest('pre.code-block')!; // it must exist, if no, there must be a bug
    if (parentContainer.hasAttribute(attrMermaidRendered)) continue;
    parentContainer.setAttribute(attrMermaidRendered, 'true');
    const source = elCodeBlock.textContent;
    if (mermaidMaxSourceCharacters >= 0 && source.length > mermaidMaxSourceCharacters) {
      displayError(parentContainer, new Error(`Mermaid source of ${source.length} characters exceeds the maximum allowed length of ${mermaidMaxSourceCharacters}.`));
      continue;
    }
    // mermaid measures text, so wait until the block has a layout, e.g. in closed <details>
    const observer = new ResizeObserver(() => {
      observer.disconnect();
      renderMermaid(source, parentContainer);
    });
    observer.observe(parentContainer);
  }
}
