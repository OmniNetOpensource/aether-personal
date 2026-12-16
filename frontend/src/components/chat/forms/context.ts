// 本文件定义对话和助手消息两层交互上下文。没有登录聊天页的提交能力时，分享与历史预览只读。
import { createContext } from 'react';
import type { AsyncResult, Atom } from 'effect/reactivity';
import type { ChatSharedFilesResult } from '../../../lib/chatApi.js';
import type { ChatMessage } from '../../../lib/ChatController.js';
import type { SubmitCredentialInput } from '../../../lib/credentials.js';
import type { FormFieldValue } from '../../../lib/forms.js';
import type { FieldGroup, FormView } from './draft.js';
import type {
  PendingCredentialRequest,
  PendingFormField,
  PendingFormRequest,
} from '../../../lib/serverEvents.js';

// 交互共享提交互斥与结果核对。提交失败时只有服务端明确拒绝的请求才可直接改填。
export interface RequestState {
  readonly busy: boolean;
  readonly error: string;
  readonly needsSync: boolean;
  readonly sync: () => void;
  readonly cancel: () => void;
}

// FormSession 的生命周期跟随待填请求，输入值、暂存反馈和未决回执不依赖虚拟列表行是否挂载。
export interface FormSession extends RequestState {
  readonly request: PendingFormRequest;
  readonly saved: boolean;
  readonly saving: boolean;
  readonly saveDraft: () => void;
  readonly values: Readonly<Record<string, FormFieldValue>>;
  readonly groups: readonly FieldGroup[];
  readonly view: FormView;
  readonly navigate: (view: FormView) => void;
  readonly recentFiles: Atom.Atom<AsyncResult.AsyncResult<ChatSharedFilesResult, unknown>>;
  readonly update: (name: string, value: FormFieldValue) => void;
  readonly submit: (values?: Readonly<Record<string, FormFieldValue>>) => void;
}

// 登录只提供提交入口，账号密码草稿留在输入组件内，不能写进表单草稿或消息。
export interface CredentialSession extends RequestState {
  readonly request: PendingCredentialRequest;
  readonly submit: (input: SubmitCredentialInput) => void;
}

// 只有主聊天列表可重选已回答的问题，重选通过常规消息发送更正。
export const InteractionContext = createContext<{
  readonly active: FormSession | null;
  readonly credential: CredentialSession | null;
  readonly sandboxAvailable: boolean;
  readonly correct: (text: string, clientMessageID: string) => Promise<string>;
} | null>(null);

// OpenUI 组件从真实消息取得身份，模型无法自定义请求 ID、终态或发送权限。
export const InteractionMessage = createContext<Pick<
  ChatMessage,
  'id' | 'formStatus' | 'isStreaming'
> | null>(null);

// 验证码与密码始终按保密字段处理，包括更新前已打开的请求。
export function isSecretField(field: PendingFormField) {
  return field.secret || field.type === 'otp' || field.type === 'password';
}

// 有保密字段的整张表单留在独立抽屉，避免把敏感草稿放进可选中、可分享的正文。
export function usesFormDrawer(request: PendingFormRequest) {
  return !request.message_id || request.fields.some(isSecretField);
}
