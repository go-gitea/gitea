import {createElementFromAttrs, queryElemChildren, toggleElem} from '../utils/dom.ts';
import {POST} from '../modules/fetch.ts';
import {showErrorToast, type Toast} from '../modules/toast.ts';
import {initDropdown} from '../modules/dropdown.ts';

const {appSubUrl} = window.config;

type TopicSearchResponse = {topics: Array<{topic_name: string}>};

export function initRepoTopicBar() {
  const mgrBtn = document.querySelector<HTMLButtonElement>('#manage_topic');
  if (!mgrBtn) return;

  const editDiv = document.querySelector('#topic_edit')!;
  const viewDiv = document.querySelector('#repo-topics')!;
  const topicDropdown = editDiv.querySelector<HTMLElement>('.ui.dropdown')!;
  const dropdown = initDropdown(topicDropdown, {
    remote: {
      url: (query) => `${appSubUrl}/explore/topics/search?q=${encodeURIComponent(query)}`,
      items: (data: TopicSearchResponse, query) => {
        const topics = data.topics.map((topic) => topic.topic_name).filter((topic) => topic !== query.toLowerCase());
        if (query && !query.includes(',')) topics.unshift(query.toLowerCase()); // a new topic can be added by the typed text
        return topics.map((topic) => createElementFromAttrs('div', {class: 'item', 'data-value': topic}, topic));
      },
    },
  });
  dropdown.search!.addEventListener('keydown', (e) => {
    const topic = dropdown.search!.value.trim().toLowerCase();
    if (e.key !== 'Enter' || dropdown.highlighted || !topic || topic.includes(',')) return; // the typed topic before its search results arrive
    if (!dropdown.values().includes(topic)) dropdown.pickValue([...dropdown.values(), topic].join(','));
    dropdown.search!.value = '';
    dropdown.onSearchInput();
  });
  let lastErrorToast: Toast | null = null;

  const setEditing = (editing: boolean) => {
    toggleElem(editDiv, editing);
    toggleElem(mgrBtn, !editing);
    toggleElem(viewDiv, !editing && viewDiv.children.length > 0);
  };

  mgrBtn.addEventListener('click', () => {
    setEditing(true);
    dropdown.show();
  });

  document.querySelector('#cancel_topic_edit')!.addEventListener('click', () => {
    lastErrorToast?.hideToast();
    setEditing(false);
    mgrBtn.focus();
  });

  document.querySelector<HTMLButtonElement>('#save_topic')!.addEventListener('click', async (e) => {
    lastErrorToast?.hideToast();
    const topics = editDiv.querySelector<HTMLInputElement>('input[name=topics]')!.value;

    const data = new FormData();
    data.append('topics', topics);

    const response = await POST((e.target as HTMLElement).getAttribute('data-link')!, {data});

    if (response.ok) {
      const responseData = await response.json();
      if (responseData.status === 'ok') {
        queryElemChildren(viewDiv, '.repo-topic', (el) => el.remove());
        if (topics.length) {
          const topicArray = topics.split(',');
          topicArray.sort();
          for (const topic of topicArray) {
            // TODO: sort items in topicDropdown, or items in edit div will have different order to the items in view div
            // !!!! it SHOULD and MUST match the code in "home_sidebar_top.tmpl" !!!!
            const link = document.createElement('a');
            link.classList.add('repo-topic', 'ui', 'large', 'label', 'gt-ellipsis');
            link.href = `${appSubUrl}/explore/repos?q=${encodeURIComponent(topic)}&topic=1`;
            link.textContent = topic;
            viewDiv.append(link);
          }
        }
        setEditing(false);
      }
    } else if (response.status === 422) {
      // how to test: input topic like " invalid topic " (with spaces), and select it from the list, then "Save"
      const responseData = await response.json();
      lastErrorToast = showErrorToast(responseData.message, {duration: 5000});
      if (responseData.invalidTopics && responseData.invalidTopics.length > 0) {
        const {invalidTopics} = responseData;
        const topicLabels = queryElemChildren(topicDropdown, '.ui.label');
        for (const [index, value] of topics.split(',').entries()) {
          if (invalidTopics.includes(value)) {
            topicLabels[index].classList.remove('green');
            topicLabels[index].classList.add('red');
          }
        }
      }
    }
  });
}
