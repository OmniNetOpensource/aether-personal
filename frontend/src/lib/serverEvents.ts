// 本文件用 Effect Schema 集中定义聊天消息共享结构与 WebSocket 实时推送事件，与后端 events.go 一一对应。

import { Schema } from 'effect';
import { AttachmentPartSchema, MessagePartSchema } from './messageAttachments.js';

// 消息中的表单与抽屉共用字段类型，保留旧请求的密码字段。
export const PendingFormFieldTypeSchema = Schema.Literals([
  'text',
  'otp',
  'password',
  'textarea',
  'number',
  'select',
  'multiselect',
  'checkbox',
  'date',
  'file',
]);
export type PendingFormFieldType = typeof PendingFormFieldTypeSchema.Type;

// PendingFormFieldSchema 描述通用表单与独立问答卡片共用的字段定义，与后端 forms.Field 一一对应。
export const PendingFormFieldSchema = Schema.Struct({
  name: Schema.String,
  label: Schema.String,
  type: PendingFormFieldTypeSchema,
  group: Schema.optional(Schema.String),
  show_if: Schema.optional(
    Schema.Struct({
      field: Schema.String,
      equals: Schema.Union([Schema.String, Schema.Boolean]),
    }),
  ),
  cascade: Schema.optional(
    Schema.Struct({
      field: Schema.String,
      cases: Schema.Array(
        Schema.Struct({ value: Schema.String, options: Schema.Array(Schema.String) }),
      ),
    }),
  ),
  searchable: Schema.optional(Schema.Boolean),
  required: Schema.optional(Schema.Boolean),
  secret: Schema.optional(Schema.Boolean),
  placeholder: Schema.optional(Schema.String),
  description: Schema.optional(Schema.String),
  options: Schema.optional(Schema.Array(Schema.String)),
  default_value: Schema.optional(Schema.Unknown),
  max_selected: Schema.optional(Schema.Number),
  unit: Schema.optional(Schema.String),
  min_date: Schema.optional(Schema.String),
  max_date: Schema.optional(Schema.String),
});
export type PendingFormField = typeof PendingFormFieldSchema.Type;

// MessageQuestionSchema 描述单条助手消息内独立问答卡片（Question/Choice/MultiChoice/QuickReply）的持久状态与选项定义。
export const MessageQuestionSchema = Schema.Struct({
  id: Schema.String,
  message_id: Schema.optional(Schema.String),
  position: Schema.Number,
  component: Schema.optional(Schema.Literals(['Question', 'Choice', 'MultiChoice', 'QuickReply'])),
  title: Schema.String,
  description: Schema.optional(Schema.String),
  submit_label: Schema.optional(Schema.String),
  fields: Schema.optional(Schema.Array(PendingFormFieldSchema)),
  status: Schema.Literals(['active', 'answered', 'skipped']),
  answer: Schema.optional(Schema.String),
});
export type MessageQuestion = typeof MessageQuestionSchema.Type;

// ChatMessageRowSchema 描述后端返回的一条用户或助手聊天消息行。
export const ChatMessageRowSchema = Schema.Struct({
  id: Schema.String,
  text: Schema.String,
  parts: Schema.optional(Schema.Array(MessagePartSchema)),
  sender: Schema.Literals(['user', 'main']),
  created_at: Schema.String,
  position: Schema.String,
  client_message_id: Schema.optional(Schema.NullOr(Schema.String)),
  form_status: Schema.optional(
    Schema.Literals(['pending', 'submitted', 'cancelled', 'superseded']),
  ),
  form_summary: Schema.optional(Schema.String),
  questions: Schema.optional(Schema.Array(MessageQuestionSchema)),
  bookmarked: Schema.optional(Schema.Boolean),
});
export type ChatMessageRow = typeof ChatMessageRowSchema.Type;

// ChatPageSchema 承载一页消息列表，后端空切片可能序列化为 null。
export const ChatPageSchema = Schema.Struct({
  messages: Schema.NullOr(Schema.Array(ChatMessageRowSchema)),
});
export type ChatPage = typeof ChatPageSchema.Type;

// ChatSearchHitSchema 表示历史搜索列表中的单条命中摘要。
export const ChatSearchHitSchema = Schema.Struct({
  id: Schema.String,
  sender: Schema.Literals(['user', 'main']),
  created_at: Schema.String,
  excerpt: Schema.String,
});
export type ChatSearchHit = typeof ChatSearchHitSchema.Type;

// PendingCredentialAccountSchema 描述同站点已保存账号的快选项，仅含 ID 与账号名。
export const PendingCredentialAccountSchema = Schema.Struct({
  id: Schema.String,
  username: Schema.String,
});
export type PendingCredentialAccount = typeof PendingCredentialAccountSchema.Type;

// PendingCredentialRequestSchema 绑定登录卡片所属的助手消息，未关联消息的旧请求仍使用抽屉。
export const PendingCredentialRequestSchema = Schema.Struct({
  id: Schema.String,
  message_id: Schema.optional(Schema.String),
  site: Schema.String,
  site_name: Schema.String,
  reason: Schema.String,
  saved_accounts: Schema.NullOr(Schema.Array(PendingCredentialAccountSchema)),
  created_at: Schema.String,
});
export type PendingCredentialRequest = typeof PendingCredentialRequestSchema.Type;

// PendingFormRequestSchema 绑定当前账号唯一可操作的请求和它所在的助手消息。
export const PendingFormRequestSchema = Schema.Struct({
  id: Schema.String,
  message_id: Schema.optional(Schema.String),
  // 独立抽屉原有的响应不包含组件类型，滚动升级期间仍可正常加载首屏。
  component: Schema.optional(
    Schema.Literals(['Form', 'Question', 'Choice', 'MultiChoice', 'Confirm', 'QuickReply']),
  ),
  title: Schema.String,
  description: Schema.optional(Schema.String),
  submit_label: Schema.optional(Schema.String),
  fields: Schema.Array(PendingFormFieldSchema),
  // 手动暂存只随首屏加载。未完成的数字仍是字符串，附件只含已上传的引用。
  draft: Schema.optional(
    Schema.Struct({
      current_group: Schema.String,
      values: Schema.Record(
        Schema.String,
        Schema.Union([
          Schema.String,
          Schema.Boolean,
          Schema.Array(Schema.String),
          AttachmentPartSchema,
        ]),
      ),
    }),
  ),
  created_at: Schema.String,
});
export type PendingFormRequest = typeof PendingFormRequestSchema.Type;

// ServerEventSchema 联合后端聊天 WebSocket 下发的全部实时推送事件，用于运行时强校验解码。
export const ServerEventSchema = Schema.Union([
  Schema.Struct({
    type: Schema.Literal('ready'),
    change_cursor: Schema.optional(Schema.String),
  }),
  Schema.Struct({
    type: Schema.Literal('messages'),
    messages: Schema.NullOr(Schema.Array(ChatMessageRowSchema)),
    change_cursor: Schema.optional(Schema.String),
    main_thinking: Schema.optional(Schema.Boolean),
    current_status: Schema.optional(Schema.String),
    main_failed: Schema.optional(Schema.Boolean),
    pending_credential_request: Schema.optional(Schema.NullOr(PendingCredentialRequestSchema)),
    pending_form_request: Schema.optional(Schema.NullOr(PendingFormRequestSchema)),
  }),
  Schema.Struct({
    type: Schema.Literal('stream_delta'),
    reply_id: Schema.String,
    seq: Schema.Number,
    delta: Schema.String,
  }),
  Schema.Struct({
    type: Schema.Literal('stream_snapshot'),
    reply_id: Schema.String,
    seq: Schema.Number,
    text: Schema.String,
  }),
  Schema.Struct({
    type: Schema.Literal('stream_reset'),
    reply_id: Schema.optional(Schema.String),
  }),
]);
export type ServerEvent = typeof ServerEventSchema.Type;

// ServerEventFromJsonSchema 直接从 WebSocket 文本帧 JSON 解码为类型安全的 ServerEvent。
export const ServerEventFromJsonSchema = Schema.fromJsonString(ServerEventSchema);
