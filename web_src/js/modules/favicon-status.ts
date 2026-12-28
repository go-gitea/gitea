import {getActionStatusIcon} from './action-status-icon.ts';
import type {ActionsStatus} from './gitea-actions.ts';
import {GET} from './fetch.ts';
import {svgRaw} from '../svg.ts';
import {parseDom, serializeXml} from '../utils.ts';
import {html, htmlRaw} from '../utils/html.ts';

export type FaviconStatus = ActionsStatus | 'merge-queue';

let currentStatus: FaviconStatus | '' = '';
let defaultFavicons: Array<[HTMLLinkElement, string]> = [];
let logoSvg = '';

function resolveTailwindTextColor(colorClass: string): string {
  const probe = document.createElement('span');
  probe.style.display = 'none';
  probe.className = colorClass;
  document.body.append(probe);
  const {color} = getComputedStyle(probe);
  probe.remove();
  return color;
}

function buildStatusFaviconSvg(status: FaviconStatus): string {
  const {name, colorClass} = status === 'merge-queue' ? {name: 'octicon-git-merge-queue', colorClass: 'tw-text-yellow'} as const : getActionStatusIcon(status, 'circle-fill');
  const color = resolveTailwindTextColor(colorClass);
  return html`<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32" viewBox="0 0 32 32"><clipPath id="badge-cutout"><path d="M0 0h32v16H16v16H0z"/></clipPath><g clip-path="url(#badge-cutout)">${htmlRaw(logoSvg)}</g><g data-actions-status-name="${status}" transform="translate(18 18)" fill="${color}" color="${color}">${svgRaw(name, 14)}</g></svg>`;
}

async function loadLogoSvg(href: string): Promise<string> {
  const resp = await GET(href);
  const svg = parseDom(await resp.text(), 'image/svg+xml').documentElement;
  if (!(svg instanceof SVGSVGElement)) return '';
  if (!svg.hasAttribute('viewBox')) svg.setAttribute('viewBox', `0 0 ${svg.width.baseVal.value} ${svg.height.baseVal.value}`);
  svg.setAttribute('width', '32');
  svg.setAttribute('height', '32');
  return serializeXml(svg);
}

export async function syncStatusFavicon(status: FaviconStatus | ''): Promise<void> {
  if (status === currentStatus) return;
  currentStatus = status;
  if (status && !logoSvg) {
    defaultFavicons = Array.from(document.querySelectorAll<HTMLLinkElement>('link[rel~="icon"]'), (link) => [link, link.href]);
    const svgFavicon = defaultFavicons.findLast(([link]) => link.type === 'image/svg+xml');
    if (svgFavicon) logoSvg = await loadLogoSvg(svgFavicon[1]);
    if (!logoSvg || status !== currentStatus) return;
  }
  const statusHref = status && `data:image/svg+xml,${encodeURIComponent(buildStatusFaviconSvg(status))}`;
  for (const [link, defaultHref] of defaultFavicons) link.href = statusHref || defaultHref;
}
