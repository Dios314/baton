import { useState } from "react";
import {
  Alert,
  App,
  Badge,
  Button,
  Card,
  DatePicker,
  Drawer,
  Empty,
  Flex,
  Form,
  Grid,
  Input,
  Modal,
  Popconfirm,
  Table,
  Tabs,
  Tag,
  Timeline,
  Typography,
  Space,
  Row,
  Col,
  Statistic,
} from "antd";
import {
  ClockCircleOutlined,
  ExportOutlined,
  FileTextOutlined,
  PauseOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  SendOutlined,
  ExperimentOutlined,
} from "@ant-design/icons";
import dayjs from "dayjs";
import {
  useActions,
  useData,
  when,
  type Project,
  type Entry,
  type Message,
  type Run,
  type Question,
  type Timer,
  type Doc,
} from "./api";
import QuestionCard from "./QuestionCard";

const labels: Record<string, string> = {
  armed: "待触发",
  fired: "已触发",
  cancelled: "已取消",
  pending: "待处理",
  consumed: "已处理",
  claimed: "处理中",
  completed: "完成",
  failed: "失败",
  suppressed: "已跳过",
  running: "执行中",
  interrupted: "已中断",
  ask: "提问",
  silent: "静默",
  send: "通知",
  answered: "已回答",
  open: "待回答",
  dismissed: "已关闭",
  expired: "已过期",
  superseded: "已失效",
};
const color = (s: string) =>
  ["failed", "expired"].includes(s)
    ? "red"
    : ["completed", "consumed", "answered"].includes(s)
      ? "green"
      : "blue";
const badge = (s: string) => <Tag color={color(s)}>{labels[s] || s}</Tag>;
const threadRule = {
  pattern: /^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,40}$/,
  message: "请输入英文、数字、下划线或短横线",
};
// Plain HTTP on a LAN is not a secure context, so randomUUID can be absent.
const uid = () =>
  Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
function FileDrawer({
  base,
  path,
  close,
}: {
  base: string;
  path: string;
  close: () => void;
}) {
  const file = useData<{ content: string }>(
    base + "/file?path=" + encodeURIComponent(path),
    false,
  );
  return (
    <Drawer open onClose={close} title={path} loading={file.isLoading}>
      {file.error ? (
        <Alert type="error" title={file.error.message} />
      ) : (
        <Typography.Paragraph copyable style={{ whiteSpace: "pre-wrap" }}>
          {file.data?.content}
        </Typography.Paragraph>
      )}
    </Drawer>
  );
}
function Compose({
  base,
  thread,
  setThread,
  demo,
  locked,
}: {
  base: string;
  thread: string;
  setThread: (v: string) => void;
  demo: boolean;
  locked: boolean;
}) {
  const { busy, submit } = useActions();
  const [form] = Form.useForm();
  const send = (type: string, text?: string) =>
    submit(
      base + "/events",
      { thread_id: thread, source_event_id: uid(), type, payload: { text } },
      "POST",
      () => form.resetFields(["text"]),
    );
  return (
    <Card title="发送事件">
      <Form
        disabled={locked || busy}
        layout="vertical"
        form={form}
        initialValues={{ thread }}
        onFinish={({ text }) => send("user.message", text)}
      >
        <Form.Item
          name="thread"
          label="线程"
          rules={[{ required: true }, threadRule]}
        >
          <Input maxLength={41} onChange={(e) => setThread(e.target.value)} />
        </Form.Item>
        <Form.Item
          name="text"
          label="消息"
          rules={[{ required: true, whitespace: true, message: "请输入内容" }]}
        >
          <Input.TextArea
            placeholder={demo ? "离线模式会回显消息" : "输入任务或补充信息"}
            autoSize={{ minRows: 3, maxRows: 8 }}
            maxLength={8000}
          />
        </Form.Item>
        <Flex wrap gap="small">
          <Button
            type="primary"
            htmlType="submit"
            icon={<SendOutlined />}
            loading={busy}
          >
            发送
          </Button>
          {demo && (
            <Button
              icon={<ExperimentOutlined />}
              onClick={() => {
                if (threadRule.pattern.test(thread)) send("demo.quote");
                else void form.validateFields(["thread"]).catch(() => {});
              }}
            >
              报价演示
            </Button>
          )}
        </Flex>
      </Form>
    </Card>
  );
}
function SchedulePane({
  base,
  thread,
  locked,
}: {
  base: string;
  thread: string;
  locked: boolean;
}) {
  const { data } = useData<Timer[]>(base + "/timers");
  const [open, setOpen] = useState(false);
  const { submit, busy } = useActions();
  return (
    <Flex vertical gap="middle">
      <Button
        type="dashed"
        icon={<PlusOutlined />}
        disabled={locked}
        onClick={() => setOpen(true)}
      >
        添加跟进
      </Button>
      <Table
        size="small"
        rowKey="timer_id"
        scroll={{ x: 530 }}
        dataSource={data}
        columns={[
          { title: "跟进内容", dataIndex: "instruction" },
          { title: "线程", dataIndex: "thread_id" },
          {
            title: "触发时间",
            dataIndex: "due_at",
            render: (v, t) => (
              <>
                {when(v)}{" "}
                {t.daily
                  ? "每天 " + t.daily
                  : t.every_seconds
                    ? "每 " + t.every_seconds + " 秒"
                    : ""}
              </>
            ),
          },
          { title: "状态", dataIndex: "state", render: badge },
          {
            title: "操作",
            render: (_, t) =>
              t.state === "armed" && (
                <Popconfirm
                  title="取消这项安排？"
                  onConfirm={() =>
                    submit(
                      base + "/timers/" + t.timer_id + "?version=" + t.version,
                      undefined,
                      "DELETE",
                    )
                  }
                >
                  <Button size="small" disabled={locked}>
                    取消
                  </Button>
                </Popconfirm>
              ),
          },
        ]}
      />
      <Modal
        title="添加跟进"
        destroyOnHidden
        open={open}
        onCancel={() => setOpen(false)}
        footer={null}
      >
        <Form
          layout="vertical"
          initialValues={{ thread }}
          onFinish={(v) =>
            submit(
              base + "/timers",
              {
                key: uid(),
                thread_id: v.thread,
                instruction: v.instruction,
                due_at: v.date.toISOString(),
              },
              "POST",
              () => setOpen(false),
            )
          }
        >
          <Form.Item
            label="线程"
            name="thread"
            rules={[{ required: true }, threadRule]}
          >
            <Input />
          </Form.Item>
          <Form.Item
            label="跟进内容"
            name="instruction"
            rules={[{ required: true, whitespace: true }]}
          >
            <Input.TextArea />
          </Form.Item>
          <Form.Item
            label="本地时间"
            name="date"
            rules={[
              { required: true },
              {
                validator: (_, v) =>
                  !v || v.isAfter(dayjs())
                    ? Promise.resolve()
                    : Promise.reject(new Error("请选择未来时间")),
              },
            ]}
          >
            <DatePicker showTime />
          </Form.Item>
          <Button type="primary" loading={busy} htmlType="submit">
            保存安排
          </Button>
        </Form>
      </Modal>
    </Flex>
  );
}
function History({ base, locked }: { base: string; locked: boolean }) {
  const runs = useData<Run[]>(base + "/runs");
  const { data } = useData<Entry[]>(base + "/events");
  const { submit } = useActions();
  return (
    <Flex vertical gap="large">
      <Table
        size="small"
        rowKey="run_id"
        dataSource={runs.data}
        pagination={{ pageSize: 8 }}
        scroll={{ x: 530 }}
        columns={[
          { title: "开始时间", dataIndex: "started_at", render: when },
          { title: "线程", dataIndex: "thread_id" },
          { title: "模型", dataIndex: "model" },
          { title: "状态", dataIndex: "state", render: badge },
          {
            title: "结果",
            render: (_, v) => v.error || labels[v.outcome ?? ""] || "—",
          },
          { title: "Token", dataIndex: "tokens" },
        ]}
      />
      <Table
        size="small"
        rowKey="event_id"
        dataSource={data}
        pagination={{ pageSize: 8 }}
        scroll={{ x: 530 }}
        columns={[
          { title: "接收时间", dataIndex: "occurred_at", render: when },
          { title: "线程", dataIndex: "thread_id" },
          { title: "事件", dataIndex: "type" },
          { title: "状态", dataIndex: "state", render: badge },
          {
            title: "操作",
            render: (_, v) =>
              v.state === "failed" && (
                <Button
                  disabled={locked}
                  onClick={() =>
                    submit(base + "/events/" + v.event_id + "/retry")
                  }
                >
                  重试
                </Button>
              ),
          },
        ]}
      />
    </Flex>
  );
}
function Documents({
  base,
  view,
}: {
  base: string;
  view: (v: string) => void;
}) {
  const { data } = useData<Doc[]>(base + "/files");
  return (
    <Table
      size="small"
      rowKey="path"
      dataSource={data}
      scroll={{ x: 460 }}
      columns={[
        {
          title: "项目文件",
          dataIndex: "path",
          render: (v) => (
            <Button
              type="link"
              icon={<FileTextOutlined />}
              onClick={() => view(v)}
            >
              {v}
            </Button>
          ),
        },
        { title: "版本", dataIndex: "revision" },
        { title: "字节", dataIndex: "bytes" },
      ]}
    />
  );
}

export default function Workspace({
  project: p,
  demo,
}: {
  project: Project;
  demo: boolean;
}) {
  const { message } = App.useApp();
  const wide = Grid.useBreakpoint().lg;
  const { submit, busy } = useActions();
  const base = "/projects/" + p.project_id;
  const frozen = p.status === "frozen";
  const paused = p.status === "paused";
  const [thread, setThread] = useState("main");
  const [path, view] = useState("");
  const q = useData<Question[]>(base + "/questions");
  const entries = useData<Entry[]>(base + "/events");
  const messages = useData<Message[]>(base + "/outbox");
  const waiting = q.data?.filter((v) => v.state === "open") ?? [];
  const feed = [
    ...(messages.data ?? [])
      .filter((m) => m.state === "delivered" && m.kind !== "question")
      .map((m) => ({
        at: m.at,
        thread: m.thread_id,
        by: "Agent",
        text: m.text,
      })),
    ...(entries.data ?? [])
      .filter((e) => e.type === "user.message" || e.type === "demo.quote")
      .map((e) => ({
        at: e.occurred_at,
        thread: e.thread_id,
        by: "你",
        text:
          e.type === "demo.quote"
            ? "开始报价演示"
            : e.payload.text || "收到消息",
      })),
    ...(q.data ?? [])
      .filter((v) => v.state !== "open")
      .map((v) => ({
        at: v.asked_at,
        thread: v.thread_id,
        by: labels[v.state],
        text: v.request.questions
          .map((item) => {
            const a = v.reply?.answers.find((a) => a.id === item.id);
            return [
              item.title,
              ...(a?.selected ?? []).map(
                (id) => item.options?.find((o) => o.id === id)?.label,
              ),
              a?.text,
            ]
              .filter(Boolean)
              .join(" ");
          })
          .join(" / "),
      })),
  ].sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  async function download() {
    try {
      const res = await fetch("/api" + base + "/export", { method: "POST" });
      if (!res.ok) {
        const body = await res.json();
        throw new Error(body.error);
      }
      const link = document.createElement("a");
      link.href = URL.createObjectURL(await res.blob());
      link.download = p.project_id + ".zip";
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 5000);
    } catch (e) {
      message.error(String(e));
    }
  }
  const cards = waiting.map((v) => (
    <QuestionCard
      key={v.question_id}
      q={v}
      base={base}
      view={view}
      locked={frozen}
    />
  ));
  const inbox = (
    <Flex gap="large" vertical={!wide} align={wide ? "start" : "stretch"}>
      {!wide && cards}
      <Flex
        vertical
        gap="middle"
        style={{ width: wide ? 340 : "100%", flexShrink: 0 }}
      >
        <Compose
          base={base}
          thread={thread}
          setThread={setThread}
          locked={frozen}
          demo={demo}
        />
        <Card
          size="small"
          title={
            <Space>
              <ClockCircleOutlined />
              下次跟进
            </Space>
          }
        >
          {p.next_timer ? when(p.next_timer) : "暂无安排"}
        </Card>
      </Flex>
      <Flex vertical gap="middle" style={{ width: "100%", minWidth: 0 }}>
        {wide && cards}
        <Card title="项目动态">
          {feed.length ? (
            <Timeline
              items={feed.map((item) => ({
                color: item.by === "Agent" ? "green" : "blue",
                title: (
                  <Space wrap>
                    {item.by}
                    <Tag>{item.thread}</Tag>
                    <Typography.Text type="secondary">
                      {when(item.at)}
                    </Typography.Text>
                  </Space>
                ),
                content: (
                  <Typography.Paragraph style={{ whiteSpace: "pre-wrap" }}>
                    {String(item.text)}
                  </Typography.Paragraph>
                ),
              }))}
            />
          ) : (
            <Empty
              description="尚无动态"
              image={Empty.PRESENTED_IMAGE_SIMPLE}
            />
          )}
        </Card>
      </Flex>
    </Flex>
  );
  const error = q.error ?? entries.error ?? messages.error;
  return (
    <Flex vertical gap="middle">
      <Flex align="center" justify="space-between" wrap gap="small">
        <Space wrap>
          <Typography.Title level={3} style={{ margin: 0 }}>
            {p.title}
          </Typography.Title>
          <Badge
            status={p.status === "active" ? "success" : "warning"}
            text={
              frozen ? "冻结" : paused ? "暂停" : p.owner ? "执行中" : "空闲"
            }
          />
        </Space>
        <Space wrap>
          <Button icon={<ExportOutlined />} onClick={download}>
            导出
          </Button>
          {frozen ? (
            <Popconfirm
              title="确认原运行实例已停用？"
              onConfirm={() =>
                submit(base + "/activate", { source_stopped: true })
              }
            >
              <Button>接管项目</Button>
            </Popconfirm>
          ) : (
            <Button
              loading={busy}
              icon={paused ? <PlayCircleOutlined /> : <PauseOutlined />}
              onClick={() => submit(base + (paused ? "/resume" : "/pause"))}
            >
              {paused ? "恢复" : "暂停"}
            </Button>
          )}
        </Space>
      </Flex>
      {error && <Alert type="error" title={error.message} />}
      {paused && (
        <Alert
          showIcon
          type="info"
          title="暂停期间继续接收事件和答复，恢复后执行。"
        />
      )}
      {frozen && (
        <Alert
          showIcon
          type="warning"
          title="导入副本当前只读。确认原实例已停用后再接管。"
        />
      )}
      <Row gutter={[12, 12]}>
        {[
          ["待处理", p.pending],
          ["等你回答", p.waiting],
          ["运行失败", p.failed],
          ["项目版本", p.revision],
        ].map(([title, v]) => (
          <Col xs={12} md={6} key={title}>
            <Card size="small">
              <Statistic title={title} value={v} />
            </Card>
          </Col>
        ))}
      </Row>
      <Tabs
        destroyOnHidden
        items={[
          { key: "inbox", label: "收件箱", children: inbox },
          {
            key: "schedule",
            label: "定时器",
            children: (
              <SchedulePane base={base} thread={thread} locked={frozen} />
            ),
          },
          {
            key: "history",
            label: "执行记录",
            children: <History base={base} locked={p.status !== "active"} />,
          },
          {
            key: "docs",
            label: "项目文件",
            children: <Documents base={base} view={view} />,
          },
        ]}
      />
      {path && <FileDrawer path={path} base={base} close={() => view("")} />}
    </Flex>
  );
}
