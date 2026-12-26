import { useState } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  App,
  ConfigProvider,
  Alert,
  Button,
  Empty,
  Flex,
  Spin,
  Modal,
  Form,
  Input,
  Upload,
  Tooltip,
} from "antd";
import { Plus, FolderUp, Layers, Activity } from "lucide-react";
import zhCN from "antd/locale/zh_CN";
import "antd/dist/reset.css";
import "./workspace.css";
import Workspace from "./Workspace";
import { useActions, useData, type Project } from "./api";

const client = new QueryClient({
  defaultOptions: { queries: { retry: 1, staleTime: 800 } },
});
function Console() {
  const projects = useData<Project[]>("/projects");
  const health = useData<{ model: string }>("/health", 15000);
  const { submit, busy } = useActions();
  const [open, setOpen] = useState(false);
  const [id, setID] = useState(localStorage.getItem("project"));
  const select = (key: string) => {
    localStorage.setItem("project", key);
    setID(key);
  };
  const current =
    projects.data?.find((p) => p.project_id === id) ?? projects.data?.[0];
  const picked = (p: Project) => {
    select(p.project_id);
    setOpen(false);
  };
  const error = projects.error || health.error;
  const actions = (
    <Flex gap={8} className="project-tools">
      <Button block icon={<Plus />} onClick={() => setOpen(true)}>
        新建项目
      </Button>
      <Tooltip title="导入项目快照">
        <Upload
          accept=".zip"
          showUploadList={false}
          beforeUpload={(f) => {
            submit("/imports", f, "POST", picked);
            return false;
          }}
        >
          <Button aria-label="导入项目" icon={<FolderUp />} loading={busy} />
        </Upload>
      </Tooltip>
    </Flex>
  );
  return (
    <>
      {projects.isLoading ? (
        <Spin fullscreen />
      ) : current ? (
        <Workspace
          key={current.project_id}
          project={current}
          projects={projects.data ?? []}
          model={health.data?.model}
          online={!error && !!health.data}
          select={select}
          create={() => setOpen(true)}
          actions={actions}
          error={error?.message}
        />
      ) : (
        <Flex
          className="first-project"
          vertical
          align="center"
          justify="center"
          gap={20}
        >
          <span className="mark">
            <Activity />
          </span>
          {error && <Alert type="error" title={error.message} />}
          <Empty
            image={<Layers size={52} strokeWidth={1.3} />}
            imageStyle={{ height: 56 }}
            description={
              <>
                <h1>从一个项目开始</h1>
                <p>在同一个地方查看对话、跟进和交付文件。</p>
              </>
            }
          >
            {actions}
          </Empty>
        </Flex>
      )}
      <Modal
        title="新建项目"
        open={open}
        destroyOnHidden
        onCancel={() => setOpen(false)}
        footer={null}
      >
        <Form
          layout="vertical"
          onFinish={(v) =>
            submit(
              "/projects",
              {
                ...v,
                timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
              },
              "POST",
              picked,
            )
          }
        >
          <Form.Item
            name="title"
            label="项目名称"
            rules={[{ required: true, whitespace: true }]}
          >
            <Input autoFocus placeholder="例如，供应商报价" maxLength={80} />
          </Form.Item>
          <Form.Item name="goal" label="项目目标">
            <Input.TextArea
              rows={3}
              maxLength={4000}
              placeholder="每次开启新会话时都会读取"
            />
          </Form.Item>
          <Flex justify="end" gap={8}>
            <Button onClick={() => setOpen(false)}>取消</Button>
            <Button htmlType="submit" type="primary" loading={busy}>
              创建项目
            </Button>
          </Flex>
        </Form>
      </Modal>
    </>
  );
}
createRoot(document.getElementById("root")!).render(
  <ConfigProvider
    locale={zhCN}
    button={{ autoInsertSpace: false }}
    theme={{
      token: {
        colorPrimary: "#5846df",
        colorInfo: "#5846df",
        colorSuccess: "#168764",
        colorText: "#212431",
        colorTextSecondary: "#667085",
        colorTextTertiary: "#7a8295",
        colorBorder: "#dfe2eb",
        colorBorderSecondary: "#edeef4",
        colorBgLayout: "#f7f8fb",
        colorFillAlter: "#f8f9fc",
        controlHeight: 36,
        borderRadius: 9,
        borderRadiusLG: 14,
        fontFamily:
          'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif',
      },
      components: {
        Button: { defaultShadow: "none", primaryShadow: "0 2px 4px #5341cb24" },
        Menu: {
          itemHeight: 40,
          itemMarginInline: 0,
          itemBg: "transparent",
          itemSelectedBg: "#ebe9ff",
          itemSelectedColor: "#5140cd",
          itemColor: "#505970",
          itemHoverBg: "#eff0f5",
          iconSize: 18,
        },
        Table: {
          headerBg: "#f8f9fb",
          headerColor: "#657087",
          headerSplitColor: "transparent",
        },
        Drawer: { paddingLG: 20 },
      },
    }}
  >
    <QueryClientProvider client={client}>
      <App>
        <Console />
      </App>
    </QueryClientProvider>
  </ConfigProvider>,
);
