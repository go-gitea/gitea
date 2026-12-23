<script lang="ts" setup>
import {computed, onBeforeUnmount, onMounted, ref, shallowRef, watch} from 'vue';
import tippy, {createSingleton} from 'tippy.js';
import type {CreateSingletonInstance, Instance} from 'tippy.js';
import {getCurrentLocale, parseDom} from '../utils.ts';
import {html} from '../utils/html.ts';
import {GET} from '../modules/fetch.ts';
import {showErrorToast} from '../modules/toast.ts';
import SvgIcon from './SvgIcon.vue';

type HeatmapData = {year: number; values: Array<{date: Date; count: number}>; textTotalContributions: string};
type HeatmapCell = {date: Date; colorIndex: number; ariaLabel: string; tooltip: string};
type MonthLabel = {monthIdx: number; weekIdx: number};
type DayLabel = {dayIdx: number; rowIdx: number};

const props = defineProps<{
  years: number[];
  initialData: HeatmapData;
  loadData: (year: number) => Promise<HeatmapData>;
  locale: {
    heatMapLocale: {months: string[]; days: string[]; on: string; more: string; less: string};
    noDataText: string;
    tooltipUnit: string;
    last12Months: string;
    previous: string;
    next: string;
  };
}>();

const colorRange = [
  'var(--color-secondary-alpha-60)',
  'var(--color-primary-light-4)',
  'var(--color-primary-light-2)',
  'var(--color-primary)',
  'var(--color-primary-dark-2)',
  'var(--color-primary-dark-4)',
];

const squareSize = 10;
const squareBorder = 2;
const cellSize = squareSize + squareBorder;
const daysInWeek = 7;
const trailingDays = 365;
const gridLeft = Math.ceil(squareSize * 2.5);
const gridTop = squareSize + squareSize / 2;

const now = new Date();
const data = shallowRef(props.initialData);
const year = computed(() => data.value.year);
const isLoading = ref(false);

const container = document.querySelector('#user-heatmap')!;
const getWeeksWidth = () => container.clientWidth - gridLeft - squareBorder;
const weeksWidth = ref(getWeeksWidth());
const resizeObserver = new ResizeObserver(() => requestAnimationFrame(() => weeksWidth.value = getWeeksWidth())); // deferred to avoid ResizeObserver loop errors

let latestFilterId = 0;

async function loadFeed(params: URLSearchParams) {
  const resp = await GET(`?${params}`);
  const elFeed = parseDom(await resp.text(), 'text/html').querySelector('#activity-feed'); // missing on error and signed-out pages
  if (!elFeed) throw new Error(`Failed to load activity feed: ${resp.status} ${resp.statusText}`);
  return elFeed;
}

async function applyFilter(params: URLSearchParams, newYear: number) {
  const filterId = ++latestFilterId;
  params.set('page', '1'); // keeps the dashboard on the Activity tab
  const elFeed = document.querySelector('#activity-feed')!;
  elFeed.classList.add('is-loading');
  isLoading.value = true;
  try {
    const [elNewFeed, newData] = await Promise.all([
      loadFeed(params),
      newYear === year.value ? data.value : props.loadData(newYear),
    ]);
    if (filterId !== latestFilterId) return;
    elFeed.replaceWith(elNewFeed);
    data.value = newData;
    window.history.replaceState(null, '', `?${params}`);
  } catch (err) {
    if (filterId === latestFilterId) showErrorToast(String(err));
  } finally {
    if (filterId === latestFilterId) {
      elFeed.classList.remove('is-loading');
      isLoading.value = false;
    }
  }
}

function changeYear(newYear: number) {
  const params = new URLSearchParams(window.location.search);
  if (newYear) {
    params.set('year', String(newYear));
  } else {
    params.delete('year');
  }
  params.delete('date');
  applyFilter(params, newYear);
}

function dateKey(d: Date): string {
  return `${d.getFullYear()}${String(d.getMonth()).padStart(2, '0')}${String(d.getDate()).padStart(2, '0')}`;
}

function shiftDate(d: Date, days: number): Date {
  const out = new Date(d);
  out.setDate(out.getDate() + days);
  return out;
}

function getWeekFirstDay() {
  const userLocale = navigator.language || 'en-US';
  try {
    // Intl.Locale.prototype.getWeekInfo() is still "Limited availability"
    const localeInfo = new Intl.Locale(userLocale);
    const weekInfo = localeInfo.getWeekInfo();
    return weekInfo.firstDay;
  } catch {
    // Fallback: countries that widely use Sunday as the first day of the week
    const region = userLocale.split('-')[1];
    const sundayRegions = ['US', 'CA', 'MX', 'JP', 'KR', 'IL', 'SA', 'IN', 'BR'];
    return !region || sundayRegions.includes(region) ? 7 : 1;
  }
}

const firstDayIdx = getWeekFirstDay() % daysInWeek; // 0 to 6

const yearWeeks = computed(() => {
  const start = year.value ? new Date(year.value, 0, 1) : shiftDate(now, -trailingDays);
  const end = year.value ? new Date(year.value + 1, 0, 1) : now;
  const padStart = (start.getDay() - firstDayIdx + daysInWeek) % daysInWeek;

  const {values} = data.value;
  const maxCount = values.length ? Math.max(...values.map((v) => v.count)) : 0;
  const max = maxCount > 0 ? Math.ceil(maxCount / 5 * 4) : 1;

  const activities = new Map<string, {count: number; colorIndex: number}>();
  for (const {date, count} of values) {
    const colorIndex = count >= max ? 4 : Math.max(1, Math.ceil((count / max) * 3));
    activities.set(dateKey(date), {count, colorIndex});
  }

  const {on} = props.locale.heatMapLocale;
  const {noDataText, tooltipUnit} = props.locale;
  const currentLocale = getCurrentLocale();

  const cursorStart = shiftDate(start, -padStart);
  const cursor = new Date(cursorStart.getFullYear(), cursorStart.getMonth(), cursorStart.getDate());
  const calendar: HeatmapCell[][] = [];
  while (cursor.getTime() < end.getTime()) {
    const week: HeatmapCell[] = [];
    for (let d = 0; d < daysInWeek; d++) {
      const hit = activities.get(dateKey(cursor));
      const dateStr = cursor.toLocaleDateString(currentLocale, {year: 'numeric', month: 'short', day: 'numeric'});
      const head = hit ? `${hit.count} ${tooltipUnit}` : noDataText;
      week.push({
        date: new Date(cursor),
        colorIndex: hit ? hit.colorIndex : 0,
        ariaLabel: `${head} ${on} ${dateStr}`,
        tooltip: html`<b>${head}</b> ${on} ${dateStr}`,
      });
      cursor.setDate(cursor.getDate() + 1);
    }
    calendar.push(week);
  }
  return calendar;
});

const weeksPerPage = computed(() => Math.min(yearWeeks.value.length, Math.max(1, Math.floor(weeksWidth.value / cellSize))));
const weekCount = computed(() => Math.max(weeksPerPage.value, yearWeeks.value.filter((week) => week[0].date <= now).length)); // future weeks only show when all fit
const weeksBack = ref(0);
watch([yearWeeks, weeksPerPage], () => weeksBack.value = 0);
const pageStart = computed(() => Math.max(0, weekCount.value - weeksPerPage.value - weeksBack.value));

const grid = computed(() => {
  const calendar = yearWeeks.value.slice(pageStart.value, pageStart.value + weeksPerPage.value);

  const monthLabels: MonthLabel[] = [];
  for (let w = 1; w < calendar.length; w++) {
    const prev = calendar[w - 1][0].date;
    const curr = calendar[w][0].date;
    if (prev.getMonth() !== curr.getMonth()) {
      monthLabels.push({monthIdx: curr.getMonth(), weekIdx: w});
    }
  }
  if (monthLabels[0]?.weekIdx > 2) monthLabels.unshift({monthIdx: calendar[0][6].date.getMonth(), weekIdx: 0});

  const dayLabels: DayLabel[] = [];
  for (let i = 0; i < daysInWeek; i++) {
    const labelDay = firstDayIdx + i;
    if (labelDay % 2 === 0) continue; // only show "Mon/Wed/Fri/Sun" because of limited vertical space
    const dayIdx = labelDay % daysInWeek;
    dayLabels.push({dayIdx, rowIdx: i});
  }

  const dayCellSize = Math.max(cellSize, weeksWidth.value / calendar.length);
  const width = gridLeft + (dayCellSize * calendar.length) + squareBorder;
  const height = gridTop + (dayCellSize * daysInWeek);
  return {calendar, monthLabels, dayLabels, cellSize: dayCellSize, width, height};
});

const legendViewBox = `${cellSize} 0 ${squareSize * (colorRange.length + 2)} ${squareSize}`;

const cellInstances = new Map<Element, Instance>();
let singleton: CreateSingletonInstance | null = null;

onMounted(() => {
  singleton = createSingleton([], {
    overrides: [],
    moveTransition: 'transform 0.1s ease-out',
    allowHTML: true,
    theme: 'tooltip',
    role: 'tooltip',
    placement: 'top',
    onTrigger: (instance, event) => instance.setContent((event.currentTarget as Element).getAttribute('data-tooltip')!), // cells are reused for other days
  });
  resizeObserver.observe(container);
  const elActiveYear = document.querySelector<HTMLElement>('#heatmap-year-nav > .active');
  if (elActiveYear) elActiveYear.parentElement!.scrollLeft = elActiveYear.offsetLeft;
});

onBeforeUnmount(() => {
  resizeObserver.disconnect();
  singleton?.destroy();
  for (const instance of cellInstances.values()) instance.destroy();
  cellInstances.clear();
});

function lazyInitTooltip(e: MouseEvent) {
  const el = e.target as Element;
  if (!singleton || cellInstances.has(el) || !el.classList.contains('heatmap-day')) return;
  cellInstances.set(el, tippy(el, {content: el.getAttribute('data-tooltip')!}));
  singleton.setInstances([...cellInstances.values()]);
}

function handleDayClick(date: Date) {
  const params = new URLSearchParams(document.location.search);
  const queryDate = params.get('date');
  // Timezone has to be stripped because toISOString() converts to UTC
  const clickedDate = new Date(date.getTime() - (date.getTimezoneOffset() * 60000)).toISOString().substring(0, 10);

  if (queryDate && queryDate === clickedDate) {
    params.delete('date');
  } else {
    params.set('date', clickedDate);
  }
  applyFilter(params, year.value);
}
</script>
<template>
  <Teleport to="#heatmap-year-nav">
    <template v-if="container.closest('.user.profile')">
      <a v-for="optionYear in years" :key="optionYear" class="item" :class="{'active': optionYear === year}" :href="`?tab=activity&year=${optionYear}`" @click.exact.prevent="changeYear(optionYear)">
        {{ optionYear || locale.last12Months }}
      </a>
    </template>
    <div v-else class="ui scrolling dropdown jump item">
      <span>{{ year || locale.last12Months }}</span>
      <SvgIcon name="octicon-triangle-down" :size="14" class="dropdown icon"/>
      <div class="menu">
        <div v-for="optionYear in years" :key="optionYear" class="item js-aria-clickable" :class="{'selected': optionYear === year}" @click="changeYear(optionYear)">
          {{ optionYear || locale.last12Months }}
        </div>
      </div>
    </div>
  </Teleport>
  <div :class="{'is-loading': isLoading}">
    <svg class="heatmap-svg" :width="grid.width" :height="grid.height" :viewBox="`0 0 ${grid.width} ${grid.height}`">
      <g class="heatmap-month-labels" :transform="`translate(${gridLeft}, 0)`">
        <text
          v-for="m in grid.monthLabels"
          :key="m.weekIdx"
          class="heatmap-month-label"
          :x="grid.cellSize * m.weekIdx"
          :y="cellSize - squareBorder"
        >
          {{ locale.heatMapLocale.months[m.monthIdx] }}
        </text>
      </g>
      <g class="heatmap-day-labels" :transform="`translate(0, ${gridTop})`">
        <text
          v-for="day in grid.dayLabels"
          :key="day.dayIdx"
          class="heatmap-day-label"
          :x="0"
          :y="(day.rowIdx + 1) * grid.cellSize - squareBorder * 2"
        >
          {{ locale.heatMapLocale.days[day.dayIdx] }}
        </text>
      </g>
      <g class="heatmap-grid" :transform="`translate(${gridLeft}, ${gridTop})`" @mouseover="lazyInitTooltip">
        <g
          v-for="(week, w) in grid.calendar"
          :key="w"
          class="heatmap-week"
          :transform="`translate(${w * grid.cellSize}, 0)`"
        >
          <template v-for="(day, d) in week" :key="d">
            <rect
              v-if="year ? day.date.getFullYear() === year : day.date < now"
              class="heatmap-day"
              :transform="`translate(0, ${d * grid.cellSize})`"
              :width="grid.cellSize - squareBorder"
              :height="grid.cellSize - squareBorder"
              :style="{fill: colorRange[day.colorIndex]}"
              :aria-label="day.ariaLabel"
              :data-tooltip="day.tooltip"
              @click="handleDayClick(day.date)"
            />
          </template>
        </g>
      </g>
    </svg>
    <div class="heatmap-footer">
      <div>{{ data.textTotalContributions }}</div>
      <div v-if="weekCount > weeksPerPage" class="heatmap-pager">
        <button class="btn interact-bg" type="button" :aria-label="locale.previous" :data-tooltip-content="locale.previous" :disabled="pageStart === 0" @click="weeksBack += weeksPerPage">
          <SvgIcon name="octicon-chevron-left" :size="12"/>
        </button>
        <button class="btn interact-bg" type="button" :aria-label="locale.next" :data-tooltip-content="locale.next" :disabled="weeksBack === 0" @click="weeksBack -= weeksPerPage">
          <SvgIcon name="octicon-chevron-right" :size="12"/>
        </button>
      </div>
      <div class="heatmap-legend">
        <div>{{ locale.heatMapLocale.less }}</div>
        <svg class="heatmap-legend-svg" :viewBox="legendViewBox" :height="squareSize">
          <rect
            v-for="(color, i) in colorRange"
            :key="i"
            :width="squareSize"
            :height="squareSize"
            :x="(i + 1) * cellSize"
            :style="{fill: color}"
          />
        </svg>
        <div>{{ locale.heatMapLocale.more }}</div>
      </div>
    </div>
  </div>
</template>
