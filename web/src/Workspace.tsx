import { useState, lazy, Suspense, type ReactNode } from "react";
import {
  Alert,
  App,
  Avatar,
  Badge,
  Button,
  Drawer,
  Flex,
  Form,
  Grid,
  Input,
  Layout,
  Menu,
  Modal,
  Popconfirm,
  Popover,
  Select,
  Spin,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import {
  Activity,
  Archive,
  ArrowUpRight,
  CalendarClock,
  CircleCheck,
  CircleHelp,
  Clock3,
  Folder,
  FolderOpen,
  Hash,
  History,
  Inbox as InboxIcon,
  Menu as MenuIcon,
  PanelLeft,
  PanelRight,
  Pause,
  Play,
  Plus,
  Radio,
  Send,
  Target,
  XCircle,
  type LucideIcon,
} from "lucide-react";
import {
  useActions,
  useData,
  clock,
  when,
  type Doc,
  type Entry,
  type Message,
  type Project,
  type Question,
  type Run,
  type Timer,
} from "./api";
import Inbox from "./Inbox";
import { FileDrawer, FileIcon, download } from "./Files";
import { threadRule } from "./api";

const Secondary = lazy(() => import("./Secondary"));
const ScheduleModal = lazy(() => import("./ScheduleModal"));
type Area = "inbox" | "schedule" | "history" | "docs";
const nav: { key: Area; label: string; icon: LucideIcon }[] = [
  { key: "inbox", label: "收件箱", icon: InboxIcon },
  { key: "schedule", label: "定时器", icon: CalendarClock },
  { key: "history", label: "执行记录", icon: History },
  { key: "docs", label: "项目文件", icon: FolderOpen },
];
type Props = {
  project: Project;
  projects: Project[];
  select: (id: string) => void;
  create: () => void;
  actions: ReactNode;
  model?: string;
  online: boolean;
  error?: string;
};
export default function Workspace({
  project: p,
  projects,
  select,
  create,
  actions,
  model,
  online,
  error,
}: Props) {
  const { message } = App.useApp();
  const screens = Grid.useBreakpoint();
  const compact = !screens.lg;
  const { submit, busy } = useActions();
  const base = "/projects/" + p.project_id;
  const demo = model === "demo",
    frozen = p.status === "frozen",
    paused = p.status === "paused";
  const [area, setArea] = useState<Area>("inbox");
  const [sidebar, setSidebar] = useState(false);
  const [narrow, setNarrow] = useState(false);
  const [info, setInfo] = useState(false);
  const [hideInfo, setHideInfo] = useState(false);
  const [creating, setCreating] = useState(false);
  const [schedule, setSchedule] = useState(false);
  const [preview, setPreview] = useState<{ path: string; revision?: number }>();
  const threadKey = "thread." + p.project_id;
  const [thread, setThread] = useState(
    localStorage.getItem(threadKey) || "main",
  );
  const [threads, setThreads] = useState<string[]>([]);
  const qs = useData<Question[]>(base + "/questions");
  const events = useData<Entry[]>(base + "/events");
  const messages = useData<Message[]>(base + "/outbox");
  const runs = useData<Run[]>(base + "/runs");
  const files = useData<Doc[]>(base + "/files", 6000);
  function view(path: string) {
    setPreview({
      path,
      revision: files.data?.find((d) => d.path === path)?.revision,
    });
  }
  const timers = useData<Timer[]>(base + "/timers", 6000);
  const goal = useData<{ content: string }>(base + "/file?path=goal.md", 30000);
  const waiting = qs.data?.filter((q) => q.state === "open") ?? [];
  const allThreads = Array.from(
    new Set([
      "main",
      ...threads,
      ...[
        ...waiting,
        ...(events.data ?? []),
        ...(qs.data ?? []),
        ...(messages.data ?? []),
        ...(timers.data ?? []),
      ].map((item) => item.thread_id),
      thread,
    ]),
  );
  const pageError =
    error ||
    [qs, events, messages, runs, files, timers, goal].find((v) => v.error)
      ?.error?.message;
  function go(where: Area) {
    setArea(where);
    setSidebar(false);
    setInfo(false);
  }
  function switchThread(t: string) {
    setThread(t);
    localStorage.setItem(threadKey, t);
    go("inbox");
  }
  function follow() {
    setInfo(false);
    setSchedule(true);
  }
  async function backup() {
    try {
      const res = await fetch("/api" + base + "/export", { method: "POST" });
      if (!res.ok) throw new Error((await res.json()).error);
      download(await res.blob(), p.project_id + ".zip");
    } catch (e) {
      message.error(String(e));
    }
  }
  const state = frozen
    ? "已冻结"
    : paused
      ? "已暂停"
      : p.owner
        ? "执行中"
        : p.waiting
          ? "等待回答"
          : p.pending
            ? "待处理"
            : "空闲";
  const menu = (
    <Flex vertical className="sidebar-content">
      <Flex className="brand" align="center" gap={10}>
        <span className="mark">
          <Activity />
        </span>
        Always-on Agent
      </Flex>
      <Flex vertical gap={10}>
        <Select
          className="project-switch"
          aria-label="选择项目"
          prefix={<Folder size={16} />}
          value={p.project_id}
          onChange={(v) => {
            select(v);
            setSidebar(false);
          }}
          options={projects.map((i) => ({
            value: i.project_id,
            label: i.title,
          }))}
        />
        {actions}
      </Flex>
      <div className="section-label">工作区</div>
      <Menu
        selectedKeys={[area]}
        onClick={({ key }) => go(key as Area)}
        items={nav.map((n) => ({
          key: n.key,
          icon: <n.icon />,
          label: (
            <Flex justify="space-between" align="center">
              {n.label}
              {n.key === "inbox" && <Badge count={p.waiting} color="#6353dd" />}
              {n.key === "history" && <Badge count={p.failed} />}
            </Flex>
          ),
        }))}
      />
      <Flex className="section-label" justify="space-between" align="center">
        对话线程
        <Tooltip title="新建线程">
          <Button
            aria-label="新建线程"
            type="text"
            size="small"
            icon={<Plus />}
            onClick={() => setCreating(true)}
          />
        </Tooltip>
      </Flex>
      <div className="thread-list">
        <Menu
          selectedKeys={area === "inbox" ? [thread] : []}
          onClick={({ key }) => switchThread(key)}
          items={allThreads.map((id) => ({
            key: id,
            icon: <Hash />,
            label: (
              <Flex align="center" gap={8}>
                <Typography.Text ellipsis={{ tooltip: id }}>
                  {id === "main" ? "主线程" : id}
                </Typography.Text>
                {waiting.some((q) => q.thread_id === id) && (
                  <Badge dot color="#e99523" />
                )}
              </Flex>
            ),
          }))}
        />
      </div>
      <Popover
        placement="topLeft"
        title="运行环境"
        content={
          <Flex vertical gap={6}>
            <span>{online ? "服务已连接" : "服务连接中"}</span>
            <span>当前模型　{model || "—"}</span>
            {demo && <span>本地演示使用预设规则，不调用模型。</span>}
            <span>项目版本　{p.revision}</span>
          </Flex>
        }
      >
        <Flex className="connection" align="center" gap={12} tabIndex={0}>
          <Avatar shape="square" size={36} icon={<Radio />} />
          <Flex vertical gap={2}>
            <strong>{demo ? "离线演示" : model || "连接中"}</strong>
            <Badge
              status={online ? "success" : "default"}
              text={online ? "服务在线" : "连接中"}
            />
          </Flex>
        </Flex>
      </Popover>
    </Flex>
  );
  const overview = (
    <div className="overview">
      <div className="goal-panel">
        <Flex align="center" gap={8}>
          <Target />
          <h3>项目目标</h3>
        </Flex>
        <Typography.Paragraph
          ellipsis={{ rows: 4, expandable: true, symbol: "展开" }}
        >
          {goal.data?.content || "尚未填写项目目标"}
        </Typography.Paragraph>
      </div>
      <section>
        <Flex justify="space-between" align="center">
          <h3>下次跟进</h3>
          <Tooltip title="添加跟进">
            <Button
              type="text"
              size="small"
              aria-label="安排跟进"
              icon={<Plus />}
              onClick={follow}
              disabled={frozen}
            />
          </Tooltip>
        </Flex>
        <Button
          className="next-time"
          type="text"
          icon={<Clock3 />}
          onClick={() => go("schedule")}
        >
          {p.next_timer ? when(p.next_timer) : "暂无安排"}
        </Button>
      </section>
      <section>
        <Flex align="center" justify="space-between">
          <h3>最近执行</h3>
          <Button type="link" size="small" onClick={() => go("history")}>
            查看全部
            <ArrowUpRight />
          </Button>
        </Flex>
        {runs.data?.length ? (
          runs.data.slice(0, 3).map((run) => {
            const ev = events.data?.find((e) => e.event_id === run.event_id);
            const action =
              ev?.type === "question.answered"
                ? "收到你的答复"
                : ev?.type === "demo.quote"
                  ? "收到模拟报价"
                  : ev?.type === "timer.due"
                    ? "定时跟进"
                    : ev?.type === "user.message"
                      ? "收到消息"
                      : "处理事件";
            const [Icon, label, tone] =
              run.state === "failed"
                ? ([XCircle, "执行失败", "red"] as const)
                : run.state === "running"
                  ? ([Activity, "执行中", "iris"] as const)
                  : run.state === "interrupted"
                    ? ([Pause, "已中断", "slate"] as const)
                    : run.outcome === "ask"
                      ? ([CircleHelp, "提出问题", "iris"] as const)
                      : run.outcome === "send"
                        ? ([Send, "发送结果", "green"] as const)
                        : ([CircleCheck, "静默完成", "slate"] as const);
            return (
              <Flex
                className="run-line"
                align="center"
                key={run.run_id}
                gap={11}
              >
                <Avatar shape="square" className={tone} icon={<Icon />} />
                <Flex vertical>
                  <strong>{label}</strong>
                  <small>{action}</small>
                </Flex>
                <Tooltip title={when(run.started_at)}>
                  <time>{clock(run.started_at)}</time>
                </Tooltip>
              </Flex>
            );
          })
        ) : (
          <p className="muted">暂无执行记录</p>
        )}
      </section>
      <section>
        <Flex justify="space-between" align="center">
          <h3>项目文件</h3>
          <Button type="link" size="small" onClick={() => go("docs")}>
            全部 {files.data?.length ?? 0}
            <ArrowUpRight />
          </Button>
        </Flex>
        {[...(files.data ?? [])]
          .sort(
            (a, b) =>
              Number(b.path.startsWith("artifacts/")) -
                Number(a.path.startsWith("artifacts/")) ||
              b.revision - a.revision,
          )
          .filter(
            (f) => !f.path.startsWith("work/") && !f.path.startsWith("inputs/"),
          )
          .slice(0, 3)
          .map((f) => (
            <Button
              className="recent-file"
              key={f.path}
              type="text"
              title={f.path}
              onClick={() => {
                setInfo(false);
                view(f.path);
              }}
              icon={<FileIcon path={f.path} />}
            >
              {f.path.split("/").at(-1)}
            </Button>
          ))}
      </section>
    </div>
  );
  const sideDetail = area === "inbox" && screens.xl;
  const other = waiting.find((q) => q.thread_id !== thread);
  return (
    <Layout className="shell">
      {!compact && !narrow && (
        <Layout.Sider theme="light" width={238} className="sidebar">
          {menu}
        </Layout.Sider>
      )}
      {compact && (
        <Drawer
          placement="left"
          size={270}
          className="sidebar"
          open={sidebar}
          onClose={() => setSidebar(false)}
          closable={false}
          styles={{ body: { padding: 0 } }}
        >
          {menu}
        </Drawer>
      )}
      <Layout className="workspace">
        <Layout.Header>
          <Flex align="center" gap={12} className="header-title">
            <Button
              type="text"
              aria-label="工作区菜单"
              icon={compact ? <MenuIcon /> : <PanelLeft />}
              onClick={() => (compact ? setSidebar(true) : setNarrow(!narrow))}
            />
            <Typography.Title ellipsis={{ tooltip: p.title }} level={4}>
              {p.title}
            </Typography.Title>
            <Tag
              variant="filled"
              className="status"
              color={
                paused || frozen ? "default" : p.waiting ? "gold" : "green"
              }
            >
              <Badge
                status={
                  frozen || paused
                    ? "default"
                    : p.waiting
                      ? "warning"
                      : "success"
                }
              />
              {state}
            </Tag>
          </Flex>
          <Flex align="center" gap={6}>
            {compact && (
              <Button
                type="text"
                aria-label="新建项目"
                title="新建项目"
                icon={<Plus />}
                onClick={create}
              />
            )}
            {frozen ? (
              <Popconfirm
                title="确认原运行实例已停用？"
                onConfirm={() =>
                  submit(base + "/activate", { source_stopped: true })
                }
              >
                <Button size="small">接管项目</Button>
              </Popconfirm>
            ) : (
              <Button
                type="text"
                aria-label={paused ? "恢复" : "暂停"}
                loading={busy}
                icon={paused ? <Play /> : <Pause />}
                onClick={() => submit(base + (paused ? "/resume" : "/pause"))}
              >
                {screens.sm ? (paused ? "恢复" : "暂停") : null}
              </Button>
            )}
            <Button
              type="text"
              aria-label="导出"
              title="导出项目"
              icon={<Archive />}
              onClick={backup}
            >
              {screens.sm ? "导出" : null}
            </Button>
            <Button
              type="text"
              aria-label="项目信息"
              title="项目信息"
              icon={<PanelRight />}
              onClick={() =>
                sideDetail ? setHideInfo(!hideInfo) : setInfo(true)
              }
            />
          </Flex>
        </Layout.Header>
        {pageError && <Alert type="error" title={pageError} showIcon />}
        {(paused || frozen) && (
          <Alert
            banner
            type={frozen ? "warning" : "info"}
            title={
              frozen
                ? "导入副本当前只读，确认旧实例已停止后再接管。"
                : "已暂停。消息与答复会保留到恢复后处理。"
            }
          />
        )}
        {p.failed > 0 && area !== "history" && (
          <Alert
            banner
            type="error"
            title={p.failed + " 条事件执行失败"}
            action={<Button onClick={() => go("history")}>查看记录</Button>}
          />
        )}
        <Layout.Content className="body">
          <div className="content">
            {other && area === "inbox" && (
              <Alert
                banner
                type="info"
                title={"线程 " + other.thread_id + " 有待答问题"}
                action={
                  <Button
                    size="small"
                    onClick={() => switchThread(other.thread_id)}
                  >
                    查看
                  </Button>
                }
              />
            )}
            {area === "inbox" ? (
              <Inbox
                base={base}
                demo={demo}
                locked={frozen}
                busy={!!p.owner}
                pending={p.pending}
                thread={thread}
                questions={qs.data ?? []}
                events={events.data ?? []}
                messages={messages.data ?? []}
                files={files.data ?? []}
                runs={runs.data ?? []}
                view={view}
                follow={follow}
                loading={qs.isLoading || events.isLoading || messages.isLoading}
              />
            ) : (
              <Suspense fallback={<Spin />}>
                <Secondary
                  area={area}
                  base={base}
                  project={p}
                  timers={timers.data ?? []}
                  files={files.data ?? []}
                  runs={runs.data ?? []}
                  events={events.data ?? []}
                  view={view}
                  follow={follow}
                />
              </Suspense>
            )}
          </div>
          {sideDetail && !hideInfo && <aside>{overview}</aside>}
        </Layout.Content>
      </Layout>
      <Drawer
        title="项目信息"
        open={info}
        onClose={() => setInfo(false)}
        styles={{ body: { padding: 0 } }}
      >
        {overview}
      </Drawer>
      <Modal
        title="新建线程"
        open={creating}
        destroyOnHidden
        footer={null}
        onCancel={() => setCreating(false)}
      >
        <Form
          layout="vertical"
          onFinish={({ id }) => {
            setThreads((prev) => [...prev, id]);
            switchThread(id);
            setCreating(false);
          }}
        >
          <Form.Item
            label="线程名"
            name="id"
            rules={[
              { required: true },
              threadRule,
              {
                validator: (_, v) =>
                  allThreads.includes(v)
                    ? Promise.reject(new Error("线程已存在"))
                    : Promise.resolve(),
              },
            ]}
          >
            <Input maxLength={41} autoFocus placeholder="例如，quote-42" />
          </Form.Item>
          <Button type="primary" htmlType="submit">
            进入线程
          </Button>
        </Form>
      </Modal>
      {schedule && (
        <Suspense fallback={<Spin fullscreen />}>
          <ScheduleModal
            thread={thread}
            base={base}
            close={() => setSchedule(false)}
          />
        </Suspense>
      )}
      {preview && (
        <FileDrawer
          {...preview}
          base={base}
          close={() => setPreview(undefined)}
        />
      )}
    </Layout>
  );
}
