import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import {
  Avatar,
  Badge,
  Button,
  Divider,
  Flex,
  Space,
  Spin,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import Bubble from "@ant-design/x/es/bubble";
import Sender from "@ant-design/x/es/sender";
import {
  Activity,
  ArrowUp,
  CalendarPlus,
  CheckCheck,
  CircleCheck,
  FlaskConical,
  Hash,
  MessagesSquare,
  Paperclip,
  UserRound,
} from "lucide-react";
import {
  useActions,
  uid,
  clock,
  when,
  type Doc,
  type Entry,
  type Message,
  type Question,
  type Run,
} from "./api";
import { Artifact } from "./Files";
import QuestionCard from "./QuestionCard";

type Props = {
  base: string;
  demo: boolean;
  locked: boolean;
  busy: boolean;
  pending: number;
  thread: string;
  questions: Question[];
  events: Entry[];
  messages: Message[];
  files: Doc[];
  runs: Run[];
  view: (path: string) => void;
  follow: () => void;
  loading: boolean;
};
type ChatItem = {
  id: string;
  at: string;
  user?: boolean;
  content: ReactNode;
  wide?: boolean;
  status?: ReactNode;
};
const questionStates: Record<string, string> = {
  answered: "已回答",
  dismissed: "已关闭",
  superseded: "已失效",
  expired: "已过期",
};

function response(q: Question) {
  return (
    q.request.questions
      .map((item) => {
        const a = q.reply?.answers.find((a) => a.id === item.id);
        if (!a) return "";
        const choice = [
          ...(a.selected ?? []).map(
            (id) => item.options?.find((o) => o.id === id)?.label || id,
          ),
          a.text,
        ]
          .filter(Boolean)
          .join("、");
        return q.request.questions.length === 1
          ? choice
          : item.title + " " + choice;
      })
      .filter(Boolean)
      .join("\n") || "未填写可选项"
  );
}

function timeline({
  base,
  locked,
  thread,
  questions,
  events,
  messages,
  files,
  runs,
  view,
}: Props) {
  const rows: ChatItem[] = [];
  const replies = new Map(
    events
      .filter((e) => e.type === "question.answered")
      .map((e) => [e.payload.question_id, e.occurred_at]),
  );
  const active: Question[] = [];
  for (const e of events) {
    if (
      e.thread_id !== thread ||
      !["user.message", "demo.quote"].includes(e.type)
    )
      continue;
    rows.push({
      id: "ev-" + e.event_id,
      at: e.occurred_at,
      user: true,
      content:
        e.type === "demo.quote"
          ? "开始报价演示"
          : String(e.payload.text || "收到消息"),
      status:
        e.state === "failed"
          ? "发送失败"
          : e.state === "pending"
            ? "排队中"
            : null,
    });
  }
  for (const q of questions) {
    if (q.thread_id !== thread) continue;
    if (q.state === "open") {
      active.push(q);
      continue;
    }
    const replied = replies.get(q.question_id);
    rows.push({
      id: "q-" + q.question_id,
      at: q.asked_at,
      content: (
        <div className="past-question">
          <Flex align="center" gap={10} wrap>
            <strong>{q.request.questions.map((i) => i.title).join(" ")}</strong>
            <Tag
              color={q.reply ? "green" : "default"}
              variant="filled"
              icon={q.reply ? <CircleCheck /> : undefined}
            >
              {questionStates[q.state] || q.state}
            </Tag>
          </Flex>
          <Typography.Paragraph className="explanation">
            {q.request.context}
          </Typography.Paragraph>
          {q.request.attachments?.map((path, i) => (
            <Button
              type="link"
              size="small"
              key={path}
              title={path}
              icon={<Paperclip />}
              onClick={() => view(path)}
            >
              {"查看附件" + (i ? i + 1 : "")}
            </Button>
          ))}
          {q.reply && !replied && <p>你的选择　{response(q)}</p>}
        </div>
      ),
    });
    if (q.reply && replied)
      rows.push({
        id: "a-" + q.question_id,
        at: replied,
        user: true,
        content: (
          <Flex align="center" gap={8}>
            <CheckCheck />
            {response(q)}
          </Flex>
        ),
      });
  }
  for (const m of messages) {
    if (
      m.thread_id !== thread ||
      m.state !== "delivered" ||
      m.kind === "question"
    )
      continue;
    const run = runs.find(
      (r) => r.event_id === m.event_id && r.state === "completed",
    );
    const outputs = run
      ? files.filter(
          (d) => d.source === run.run_id && d.path.startsWith("artifacts/"),
        )
      : [];
    let text = m.text;
    for (const f of outputs) text = text.replace("，见 " + f.path + "。", "。");
    rows.push({
      id: "m-" + m.notification_id,
      at: m.at,
      wide: !!outputs.length,
      content: (
        <>
          <div className="message-text">{text}</div>
          {outputs.map((d) => (
            <Artifact
              key={d.path + "-" + d.sha256}
              base={base}
              doc={d}
              view={view}
            />
          ))}
        </>
      ),
    });
  }
  rows.sort((a, b) => Date.parse(a.at) - Date.parse(b.at));
  for (const q of active.reverse())
    rows.push({
      id: "open-" + q.question_id,
      at: q.asked_at,
      wide: true,
      content: <QuestionCard q={q} base={base} locked={locked} view={view} />,
    });
  return rows;
}

export default function Inbox(props: Props) {
  const { base, demo, locked, busy, pending, thread, follow, loading } = props;
  const items = timeline(props);
  const { submit, busy: sending } = useActions();
  const [drafts, update] = useState<Record<string, string>>({});
  const draft = drafts[thread] ?? "";
  const change = (value: string) =>
    update((prev) => ({ ...prev, [thread]: value }));
  const scroller = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const last = items.at(-1)?.id;
  useLayoutEffect(() => {
    const box = scroller.current,
      list = content.current;
    if (!box || !list) return;
    const scroll = () => {
      if (following.current) box.scrollTop = box.scrollHeight;
    };
    following.current = true;
    scroll();
    const size = new ResizeObserver(scroll);
    size.observe(list);
    return () => size.disconnect();
  }, [thread, last, loading]);
  function send(type: string) {
    if (sending || locked || (type === "user.message" && !draft.trim())) return;
    submit(
      base + "/events",
      {
        thread_id: thread,
        source_event_id: uid(),
        type,
        payload: type === "user.message" ? { text: draft.trim() } : {},
      },
      "POST",
      () => {
        if (type === "user.message")
          update((prev) =>
            prev[thread] === draft ? { ...prev, [thread]: "" } : prev,
          );
      },
    );
  }
  const ask = items.find((i) => i.id.startsWith("open-"));
  return (
    <div className="inbox">
      <div
        className="conversation-scroll"
        ref={scroller}
        onScroll={(e) => {
          const box = e.currentTarget;
          following.current =
            box.scrollHeight - box.scrollTop - box.clientHeight < 75;
        }}
      >
        <div
          className="conversation"
          ref={content}
          role="log"
          aria-label="对话记录"
        >
          {loading ? (
            <Spin />
          ) : !items.length ? (
            <Flex
              className="welcome"
              vertical
              gap={12}
              align="center"
              justify="center"
            >
              <Avatar
                size={60}
                shape="square"
                className="iris"
                icon={<MessagesSquare size={30} />}
              />
              <h2>开始一段对话</h2>
              <p>
                {demo
                  ? "点击「报价演示」，体验提问、答复与交付。"
                  : "发送消息，或安排下一次跟进。"}
              </p>
            </Flex>
          ) : (
            items.map((item, i) => {
              const stamp = new Date(item.at);
              const separator =
                !i ||
                stamp.toDateString() !==
                  new Date(items[i - 1].at).toDateString();
              return (
                <div key={item.id} className="conversation-item">
                  {separator && (
                    <Divider plain>
                      {stamp.toLocaleDateString("zh-CN", {
                        month: "long",
                        day: "numeric",
                        weekday: "short",
                      })}
                    </Divider>
                  )}
                  <Bubble
                    placement={item.user ? "end" : "start"}
                    variant={item.user ? "filled" : "borderless"}
                    rootClassName={item.user ? "from-user" : "from-agent"}
                    styles={
                      item.wide
                        ? {
                            body: { flex: 1, minWidth: 0, maxWidth: "100%" },
                            content: { width: "100%" },
                          }
                        : {}
                    }
                    avatar={
                      <Avatar
                        shape="square"
                        size={32}
                        icon={item.user ? <UserRound /> : <Activity />}
                      />
                    }
                    header={
                      <Space size={9}>
                        {!item.user && <b>Agent</b>}
                        <time title={when(item.at)}>{clock(item.at)}</time>
                        {item.user && <b>你</b>}
                        {item.status}
                      </Space>
                    }
                    content={item.content}
                  />
                </div>
              );
            })
          )}
          {busy && <Badge status="processing" text="正在处理…" />}
        </div>
      </div>
      <div className="composer">
        <Sender
          value={draft}
          onChange={change}
          onSubmit={() => send("user.message")}
          autoSize={{ minRows: 1, maxRows: 5 }}
          disabled={locked}
          readOnly={sending}
          placeholder={
            locked
              ? "项目已冻结"
              : ask
                ? "可以继续发消息，回答问题请用上方选项"
                : demo
                  ? "输入消息，或试试下方的报价演示…"
                  : "输入消息，Shift + Enter 换行"
          }
          suffix={false}
          footer={
            <Flex gap={6} align="center" wrap>
              {demo && (
                <Button
                  type="text"
                  icon={<FlaskConical />}
                  onClick={() => send("demo.quote")}
                  disabled={locked || sending}
                >
                  报价演示
                </Button>
              )}
              <Button
                type="text"
                icon={<CalendarPlus />}
                onClick={follow}
                disabled={locked}
              >
                添加跟进
              </Button>
              <Tooltip title="按 Enter 发送">
                <Button
                  className="send"
                  type="primary"
                  icon={<ArrowUp />}
                  aria-label="发送"
                  loading={sending}
                  disabled={!draft.trim() || locked}
                  onClick={() => send("user.message")}
                />
              </Tooltip>
            </Flex>
          }
        />
        <Flex justify="space-between" className="composer-hint" gap={10}>
          <Space size={4}>
            <Hash />
            {thread === "main" ? "主线程" : thread}
          </Space>
          <span>
            {pending
              ? pending + " 条待处理"
              : demo
                ? "离线演示 · 普通消息仅回显"
                : "Enter 发送 · Shift + Enter 换行"}
          </span>
        </Flex>
      </div>
    </div>
  );
}
