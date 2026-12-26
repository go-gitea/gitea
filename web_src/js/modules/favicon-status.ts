import {getActionStatusIcon} from './action-status-icon.ts';
import type {ActionsStatus} from './gitea-actions.ts';
import {GET} from './fetch.ts';
import {svgParseOuterInner} from '../svg.ts';
import {blobToDataURI} from '../utils.ts';
import {html, htmlRaw} from '../utils/html.ts';

// the page's own favicon is drawn on this canvas, sized like the default favicon's viewBox
const faviconViewBoxWidth = 640;
const faviconViewBoxHeight = 640;

// the status badge is rendered in the bottom-right corner, following GitHub Actions favicon proportions
const badgeIconSize = 16;
const badgeSizeRatio = 340 / 640;
const badgeMargin = 6;
const badgeDrawSize = faviconViewBoxWidth * badgeSizeRatio;
const badgeX = faviconViewBoxWidth - badgeDrawSize - badgeMargin;
const badgeY = faviconViewBoxHeight - badgeDrawSize - badgeMargin;
const badgeScale = badgeDrawSize / badgeIconSize;
// white ring behind the badge so it stands out from the logo, like GitHub's favicon
const badgeCenter = badgeDrawSize / 2;
const badgeRingRadius = badgeCenter + badgeDrawSize * 0.08;

let currentStatus: ActionsStatus | null = null;
const defaultFaviconHrefs = new Map<HTMLLinkElement, string>();
const faviconDataUrlCache = new Map<ActionsStatus, string>();
let defaultFaviconDataUrl: Promise<string> | null = null;
let colorProbe: HTMLElement | null = null;

function rememberDefaultFaviconHrefs() {
  if (defaultFaviconHrefs.size > 0) return;
  for (const link of document.querySelectorAll<HTMLLinkElement>('link[rel~="icon"]')) {
    defaultFaviconHrefs.set(link, link.href);
  }
}

function resolveTailwindTextColor(colorClass: string): string {
  if (!colorProbe) {
    colorProbe = document.createElement('span');
    colorProbe.style.display = 'none';
    document.body.append(colorProbe);
  }
  colorProbe.className = colorClass;
  return getComputedStyle(colorProbe).color || '#000000';
}

function buildStatusIconMarkup(status: ActionsStatus): string {
  const {name, colorClass} = getActionStatusIcon(status, 'circle-fill');
  const color = resolveTailwindTextColor(colorClass);
  const {svgInnerHtml} = svgParseOuterInner(name);
  const coloredInner = svgInnerHtml.replaceAll('currentColor', () => color);
  const ring = html`<circle cx="${badgeX + badgeCenter}" cy="${badgeY + badgeCenter}" r="${badgeRingRadius}" fill="#ffffff"/>`;
  const badge = html`<g data-actions-status-name="${status}" transform="translate(${badgeX}, ${badgeY}) scale(${badgeScale})" fill="${color}" color="${color}">${htmlRaw(coloredInner)}</g>`;
  return html`${htmlRaw(ring)}${htmlRaw(badge)}`;
}

export function buildStatusFaviconSvg(status: ActionsStatus, faviconHref: string): string {
  return html`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${faviconViewBoxWidth} ${faviconViewBoxHeight}"><image href="${faviconHref}" width="${faviconViewBoxWidth}" height="${faviconViewBoxHeight}"/>${htmlRaw(buildStatusIconMarkup(status))}</svg>`;
}

// embedded as PNG: a favicon can't load other URLs, and Firefox doesn't render raster images nested in an embedded SVG
async function loadDefaultFaviconDataUrl(): Promise<string> {
  rememberDefaultFaviconHrefs();
  const [href] = defaultFaviconHrefs.values();
  const resp = await GET(href);
  const img = new Image();
  img.src = await blobToDataURI(await resp.blob());
  await img.decode(); // the URL is the icon the page links, so a response that isn't an image isn't expected
  const canvas = document.createElement('canvas');
  canvas.width = canvas.height = 128;
  const scale = canvas.width / Math.max(img.naturalWidth, img.naturalHeight);
  const [width, height] = [img.naturalWidth * scale, img.naturalHeight * scale];
  canvas.getContext('2d')!.drawImage(img, (canvas.width - width) / 2, (canvas.height - height) / 2, width, height);
  return canvas.toDataURL();
}

async function buildStatusFaviconDataUrl(status: ActionsStatus): Promise<string> {
  const cached = faviconDataUrlCache.get(status);
  if (cached) return cached;
  defaultFaviconDataUrl ??= loadDefaultFaviconDataUrl();
  const dataUrl = `data:image/svg+xml,${encodeURIComponent(buildStatusFaviconSvg(status, await defaultFaviconDataUrl))}`;
  faviconDataUrlCache.set(status, dataUrl);
  return dataUrl;
}

function setFaviconHref(href: string) {
  rememberDefaultFaviconHrefs();
  for (const link of defaultFaviconHrefs.keys()) {
    if (link.isConnected) link.href = href;
  }
}

export async function syncActionRunFavicon(status: ActionsStatus | ''): Promise<void> {
  if (status === '') {
    resetActionFavicon();
    return;
  }
  if (status === currentStatus) return;
  currentStatus = status;
  const dataUrl = await buildStatusFaviconDataUrl(status);
  if (status === currentStatus) setFaviconHref(dataUrl);
}

// the combined commit status of a pull request, see CommitStatusStates.Combine
export type CombinedCommitStatusState = '' | 'success' | 'failure' | 'pending';
const commitStatusFaviconStatus: Record<CombinedCommitStatusState, ActionsStatus | ''> = {
  '': '',
  success: 'success',
  failure: 'failure',
  pending: 'waiting', // same yellow dot as the commit status icon
};

export function syncCommitStatusFavicon(state: CombinedCommitStatusState): Promise<void> {
  return syncActionRunFavicon(commitStatusFaviconStatus[state]);
}

export function resetActionFavicon(): void {
  if (currentStatus === null) return;
  rememberDefaultFaviconHrefs();
  for (const [link, href] of defaultFaviconHrefs) {
    if (link.isConnected) link.href = href;
  }
  currentStatus = null;
}
