// 本文件按服务端声明的顺序生成可见字段、草稿和分组。打开时恢复手动暂存，后续编辑只使用当前输入。
import { isFormAttachment, type FormFieldValue } from '../../../lib/forms.js';
import type { PendingFormField, PendingFormRequest } from '../../../lib/serverEvents.js';
import { isSecretField } from './context.js';

// 分组以原始首字段为键。显隐变化只改变组内可见项，不会让其余字段重新分页。
export interface FieldGroup {
  readonly id: string;
  readonly title: string;
  readonly fields: PendingFormField[];
}

// 展开全部和核对时记住原先正在修改的分组，返回后可接着填写。
export interface FormView {
  readonly mode: 'group' | 'all' | 'review';
  readonly group: string | null;
  readonly collapsed?: readonly string[];
}

// 一份草稿对应一个待答请求，提交时只发送 values。
interface FormDraft {
  readonly id?: string;
  readonly saved: boolean;
  readonly groups: readonly FieldGroup[];
  readonly values: Readonly<Record<string, FormFieldValue>>;
  readonly view: FormView;
}

const fieldsPerGroup = 6;

// 简短输入和快捷回答保持原有交互。显式分组也可以让少量网页字段先经过核对。
export function usesGroupedForm(request: PendingFormRequest) {
  return (
    request.fields.length > fieldsPerGroup ||
    request.fields.some(
      (field) =>
        field.group || field.show_if || field.cascade || field.type === 'file' || field.searchable,
    )
  );
}

// 即使文件选填，用户选中后也要等到上传成功或明确移除才可提交。
export function needsAnswer(field: PendingFormField, value: FormFieldValue) {
  if (isFormAttachment(value)) return value.status !== 'ready';
  // 数字键盘配合文本输入保留负号、指数等中间状态，选填项也不能把无效输入当成空值。
  if (field.type === 'number' && typeof value === 'string' && value.trim()) {
    const number = value.trim();
    return (
      number.length > 64 ||
      !/^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(number) ||
      !Number.isFinite(Number(number))
    );
  }
  if (!field.required) return false;
  if (typeof value === 'boolean') return !value;
  if (typeof value === 'string') return !(field.type === 'password' ? value : value.trim());
  return value.length === 0;
}

// 只按已登记的字段预填，保密内容不接受默认值。切换级联上级时即使新列表有同名选项也要重选。
function initialValue(field: PendingFormField, reset: boolean): FormFieldValue {
  const value = reset || isSecretField(field) ? undefined : field.default_value;
  if (field.type === 'checkbox') return value === true;
  if (field.type === 'multiselect') return Array.isArray(value) ? value : [];
  return typeof value === 'string' ? value : '';
}

// 一次顺序遍历同时完成条件判断与多级候选切换，隐藏字段不会留在摘要、必填统计或提交值中。
export function formDraft(
  request: PendingFormRequest | null,
  change?: { previous: FormDraft; name: string; value: FormFieldValue },
): FormDraft {
  const values: Record<string, FormFieldValue> = Object.create(null);
  const sections: FieldGroup[] = [];
  let groupName: string | undefined;
  let count = 0;
  const previous = change?.previous;
  const snapshot = previous ? undefined : request?.draft;
  for (const field of request?.fields ?? []) {
    if (
      !sections.length ||
      field.group !== groupName ||
      (!field.group && count === fieldsPerGroup)
    ) {
      sections.push({
        id: field.name,
        title: field.group || '第 ' + (sections.length + 1) + ' 组',
        fields: [],
      });
      groupName = field.group;
      count = 0;
    }
    count++;
    const { name, show_if: condition, cascade } = field;
    if (condition && values[condition.field] !== condition.equals) continue;
    const branch = cascade?.cases.find((item) => item.value === values[cascade.field]);
    if (cascade && !branch) continue;
    sections[sections.length - 1].fields.push(
      branch ? { ...field, options: branch.options } : field,
    );

    // 条件隐藏期间上级可能已更换。级联重新出现时不能沿用最初分支的预填答案。
    const reset = Boolean(
      cascade &&
      previous &&
      (!Object.hasOwn(previous.values, name) ||
        previous.values[cascade.field] !== values[cascade.field]),
    );
    if (change?.name === name) values[name] = change.value;
    else if (!reset && previous && Object.hasOwn(previous.values, name))
      values[name] = previous.values[name];
    else if (snapshot && !isSecretField(field) && Object.hasOwn(snapshot.values, name)) {
      // 保留明确清空的文本、未勾选和空多选。已暂存的附件无需重新上传。
      const saved = snapshot.values[name];
      values[name] =
        typeof saved === 'object' && 'type' in saved ? { status: 'ready', part: saved } : saved;
    } else values[name] = initialValue(field, reset);
  }

  // 预填完成时可以直接核对。只有选填项的空白表单仍先展示输入。
  const groups = sections.filter((group) => group.fields.length > 0);
  const missing = groups.find((group) =>
    group.fields.some((field) => needsAnswer(field, values[field.name])),
  );
  const start = missing ?? groups[0];
  const ready =
    !missing &&
    request?.fields.some((field) => field.required && Object.hasOwn(values, field.name));
  const view: FormView = previous?.view ?? {
    mode: ready && !snapshot?.current_group ? 'review' : 'group',
    group: snapshot?.current_group || start?.id || null,
  };
  return {
    id: request?.id,
    saved: !!snapshot,
    values,
    groups,
    view:
      view.group !== null && !groups.some((group) => group.id === view.group)
        ? { ...view, group: start.id }
        : view,
  };
}
