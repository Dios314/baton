import {
  Alert,
  Button,
  Flex,
  Popconfirm,
  Table,
  Tag,
  Typography,
  Empty,
} from "antd";
import {
  CalendarDays,
  Plus,
  CalendarClock,
  History,
  FolderOpen,
} from "lucide-react";
import {
  when,
  useActions,
  type Project,
  type Timer,
  type Entry,
  type Doc,
  type Run,
} from "./api";
import { FileIcon } from "./Files";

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
};
const badge = (s: string) => (
  <Tag
    color={
      s === "failed"
        ? "red"
        : ["completed", "consumed", "fired"].includes(s)
          ? "green"
          : "default"
    }
  >
    {labels[s] || s}
  </Tag>
);
type Props = {
  area: "schedule" | "history" | "docs";
  base: string;
  project: Project;
  timers: Timer[];
  events: Entry[];
  runs: Run[];
  files: Doc[];
  view: (path: string) => void;
  follow: () => void;
};

export default function Secondary({
  area,
  base,
  project,
  timers,
  runs,
  events,
  files,
  view,
  follow,
}: Props) {
  const { submit } = useActions();
  const frozen = project.status === "frozen";
  const [Icon, title] = (
    {
      schedule: [CalendarClock, "定时器"],
      history: [History, "执行记录"],
      docs: [FolderOpen, "项目文件"],
    } as const
  )[area];
  return (
    <div className="secondary">
      <Flex justify="space-between" align="center" wrap gap={12}>
        <Flex align="center" gap={10}>
          <Icon />
          <h2>{title}</h2>
        </Flex>
        {area === "schedule" && (
          <Button
            type="primary"
            icon={<Plus />}
            onClick={follow}
            disabled={frozen}
          >
            添加跟进
          </Button>
        )}
      </Flex>
      {area === "schedule" &&
        (timers.length ? (
          <Table
            rowKey="timer_id"
            scroll={{ x: 620 }}
            dataSource={timers}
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
                          base +
                            "/timers/" +
                            t.timer_id +
                            "?version=" +
                            t.version,
                          undefined,
                          "DELETE",
                        )
                      }
                    >
                      <Button size="small" disabled={frozen}>
                        取消
                      </Button>
                    </Popconfirm>
                  ),
              },
            ]}
          />
        ) : (
          <Empty
            image={<CalendarDays size={46} />}
            styles={{ image: { height: 54 } }}
            description="还没有安排跟进"
          />
        ))}
      {area === "docs" && (
        <Table
          rowKey="path"
          dataSource={files}
          scroll={{ x: 590 }}
          columns={[
            {
              title: "文件",
              dataIndex: "path",
              render: (v: string) => (
                <Button
                  type="link"
                  icon={<FileIcon path={v} />}
                  onClick={() => view(v)}
                >
                  {v}
                </Button>
              ),
            },
            { title: "版本", dataIndex: "revision", width: 76 },
            {
              title: "大小",
              dataIndex: "bytes",
              width: 110,
              render: (v: number) => v.toLocaleString() + " B",
            },
          ]}
        />
      )}
      {area === "history" && (
        <>
          <Typography.Title level={5}>运行</Typography.Title>
          <Table
            rowKey="run_id"
            dataSource={runs}
            pagination={{ pageSize: 10, hideOnSinglePage: true }}
            scroll={{ x: 630 }}
            columns={[
              { title: "开始时间", dataIndex: "started_at", render: when },
              { title: "线程", dataIndex: "thread_id" },
              { title: "模型", dataIndex: "model" },
              { title: "状态", dataIndex: "state", render: badge },
              {
                title: "结果",
                render: (_, v) => v.error || labels[v.outcome ?? ""] || "—",
              },
              { title: "Token", dataIndex: "tokens", render: (v) => v ?? "—" },
            ]}
          />
          <Typography.Title level={5}>入站事件</Typography.Title>
          <Table
            rowKey="event_id"
            dataSource={events}
            pagination={{ pageSize: 10, hideOnSinglePage: true }}
            scroll={{ x: 610 }}
            columns={[
              { title: "事件时间", dataIndex: "occurred_at", render: when },
              { title: "线程", dataIndex: "thread_id" },
              { title: "事件", dataIndex: "type" },
              { title: "状态", dataIndex: "state", render: badge },
              {
                title: "操作",
                render: (_, v) =>
                  v.state === "failed" ? (
                    <Button
                      disabled={project.status !== "active"}
                      onClick={() =>
                        submit(base + "/events/" + v.event_id + "/retry")
                      }
                    >
                      重试
                    </Button>
                  ) : (
                    "—"
                  ),
              },
            ]}
          />
          {events.some((e) => e.state === "failed") && (
            <Alert type="warning" title="重试前请先核实外部操作是否已生效。" />
          )}
        </>
      )}
    </div>
  );
}
