import {DropzoneCustomEventUploadDone} from './dropzone.ts';
import {initRepoPagesSettings, initRepoPagesVersions} from './repo-pages.ts';

vi.mock('./dropzone.ts', () => ({
  DropzoneCustomEventUploadDone: 'dropzone-custom-upload-done',
  initDropzone: (el: HTMLElement) => ({on: el.addEventListener.bind(el)}),
}));

test('only the selected Pages source contributes form data', () => {
  document.body.innerHTML = `
    <form>
      <select id="pages-source-type">
        <option value="artifact" selected>Actions or upload</option>
        <option value="branch">Branch</option>
      </select>
      <fieldset data-pages-source-panel="artifact"><input name="source_branch" value="release"></fieldset>
      <fieldset data-pages-source-panel="branch">
        <input type="hidden" name="source_branch" value="main">
        <input name="source_path" value="docs">
      </fieldset>
    </form>`;
  const form = document.querySelector('form')!;
  const source = form.querySelector('select')!;
  initRepoPagesSettings(form);
  expect([...new FormData(form)]).toEqual([['source_branch', 'release']]);

  source.value = 'branch';
  source.dispatchEvent(new Event('change'));
  expect([...new FormData(form)]).toEqual([['source_branch', 'main'], ['source_path', 'docs']]);
});

test('a staged Pages upload can be retried and submits only after success', async () => {
  document.body.innerHTML = '<form data-pages-upload><div class="dropzone"></div></form>';
  const form = document.querySelector('form')!;
  const dropzone = form.querySelector('.dropzone')!;
  const requestSubmit = vi.spyOn(form, 'requestSubmit').mockImplementation(() => {});
  await initRepoPagesVersions(form);

  dropzone.dispatchEvent(new Event('addedfile'));
  dropzone.dispatchEvent(new Event('error'));
  expect(dropzone.classList.contains('disabled')).toBe(false);
  expect(requestSubmit).not.toHaveBeenCalled();
  dropzone.dispatchEvent(new Event('addedfile'));
  dropzone.dispatchEvent(new Event(DropzoneCustomEventUploadDone));
  expect(requestSubmit).toHaveBeenCalledOnce();
});
