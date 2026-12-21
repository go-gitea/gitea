import {createApp} from 'vue';
import {translateMonth, translateDay} from '../utils.ts';
import {GET} from '../modules/fetch.ts';
import {trString} from '../modules/i18n.ts';

type HeatmapResponse = {
  heatmapData: Array<[number, number]>; // [[1617235200, 2]] = [unix timestamp, count]
  totalContributions: number;
};

export async function initHeatmap() {
  const el = document.querySelector<HTMLElement>('#user-heatmap');
  if (!el) return;

  const loadData = async (year: number) => {
    const url = el.getAttribute('data-heatmap-url')!;
    const resp = await GET(`${url}?year=${year}`);
    if (!resp.ok) throw new Error(`Failed to load heatmap data: ${resp.status} ${resp.statusText}`);
    const {heatmapData, totalContributions} = await resp.json() as HeatmapResponse;

    const heatmap: Record<string, number> = {};
    for (const [timestamp, contributions] of heatmapData) {
      // Convert to user timezone and sum contributions by date
      const dateStr = new Date(timestamp * 1000).toDateString();
      heatmap[dateStr] = (heatmap[dateStr] || 0) + contributions;
    }

    const values = Object.entries(heatmap).map(([dateStr, count]) => {
      return {date: new Date(dateStr), count};
    });

    const totalFormatted = totalContributions.toLocaleString();
    const textTotalContributions = trString(el.getAttribute('data-locale-total-contributions')!, totalFormatted);
    return {year, values, textTotalContributions};
  };

  try {
    const firstYear = Number(el.getAttribute('data-user-created-year'));
    const currentYear = new Date().getFullYear();
    const years = [0, ...Array.from({length: currentYear - firstYear + 1}, (_, idx) => currentYear - idx)]; // 0 means the last 12 months
    const urlYear = Number(new URLSearchParams(window.location.search).get('year'));
    const initialData = await loadData(years.includes(urlYear) ? urlYear : 0);

    // last heatmap tooltip localization attempt https://github.com/go-gitea/gitea/pull/24131/commits/a83761cbbae3c2e3b4bced71e680f44432073ac8
    const locale = {
      heatMapLocale: {
        months: new Array(12).fill(undefined).map((_, idx) => translateMonth(idx)),
        days: new Array(7).fill(undefined).map((_, idx) => translateDay(idx)),
        on: ' - ', // no correct locale support for it, because in many languages the sentence is not "something on someday"
        more: el.getAttribute('data-locale-more'),
        less: el.getAttribute('data-locale-less'),
      },
      tooltipUnit: 'contributions',
      noDataText: el.getAttribute('data-locale-no-contributions'),
      last12Months: el.getAttribute('data-locale-last-12-months'),
      previous: el.getAttribute('data-locale-previous'),
      next: el.getAttribute('data-locale-next'),
    };

    const {default: ActivityHeatmap} = await import('../components/ActivityHeatmap.vue');
    const View = createApp(ActivityHeatmap, {years, initialData, loadData, locale});
    View.mount(el);
    el.classList.remove('is-loading');
  } catch (err) {
    console.error('Heatmap failed to load', err);
    el.textContent = 'Heatmap failed to load';
  }
}
