import { useState } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  App,
  ConfigProvider,
  Layout,
  Typography,
  Alert,
  Button,
  Tag,
  Flex,
  Space,
  Select,
  Empty,
  Spin,
  Modal,
  Form,
  Input,
  Upload,
  Card,
  Grid,
} from "antd";
import {
  PlusOutlined,
  CloudUploadOutlined,
  DeploymentUnitOutlined,
} from "@ant-design/icons";
import zhCN from "antd/locale/zh_CN";
import "antd/dist/reset.css";
import Workspace from "./Workspace";
import { useActions, useData, type Project } from "./api";

const client = new QueryClient();
function Console() {
  const projects = useData<Project[]>("/projects");
  const health = useData<{ model: string }>("/health", 15000);
  const { submit, busy } = useActions();
  const [open, setOpen] = useState(false);
  const [id, setID] = useState(localStorage.getItem("project"));
  const wide = Grid.useBreakpoint().md;
  const select = (id: string) => {
    localStorage.setItem("project", id);
    setID(id);
  };
  const current =
    projects.data?.find((p) => p.project_id === id) ?? projects.data?.[0];
  const picked = (p: Project) => {
    select(p.project_id);
    setOpen(false);
  };
  const demo = health.data?.model === "demo";
  const error = projects.error || health.error;
  return (
    <Layout style={{ minHeight: "100vh" }}>
      <Layout.Header
        style={{
          height: "auto",
          lineHeight: "normal",
          padding: wide ? "14px 5%" : "14px",
        }}
      >
        <Flex wrap align="center" justify="space-between" gap="middle">
          <Space size="middle">
            <Typography.Title level={4} style={{ margin: 0, color: "white" }}>
              <DeploymentUnitOutlined /> Always-on Agent
            </Typography.Title>
            <Tag color={demo ? "gold" : "geekblue"}>
              {demo ? "离线演示" : (health.data?.model ?? "连接中")}
            </Tag>
          </Space>
          <Flex wrap gap="small" align="center">
            {current && (
              <Select
                aria-label="选择项目"
                value={current.project_id}
                onChange={select}
                style={{ width: wide ? 200 : 142 }}
                options={projects.data?.map((p) => ({
                  label: p.title,
                  value: p.project_id,
                }))}
              />
            )}
            <Button
              type="primary"
              icon={<PlusOutlined />}
              onClick={() => setOpen(true)}
            >
              新建项目
            </Button>
            <Upload
              accept=".zip"
              showUploadList={false}
              beforeUpload={(f) => {
                submit("/imports", f, "POST", picked);
                return false;
              }}
            >
              <Button icon={<CloudUploadOutlined />} loading={busy}>
                导入
              </Button>
            </Upload>
          </Flex>
        </Flex>
      </Layout.Header>
      <Layout.Content
        style={{
          maxWidth: 1280,
          width: "100%",
          margin: "0 auto",
          padding: wide ? "30px 5%" : "16px",
        }}
      >
        {error && <Alert type="error" title={error.message} showIcon />}
        {projects.isLoading ? (
          <Spin />
        ) : current ? (
          <Workspace key={current.project_id} project={current} demo={demo} />
        ) : (
          <Card>
            <Empty description="创建项目，开始接收事件、跟进任务和处理提问。">
              <Button type="primary" onClick={() => setOpen(true)}>
                创建第一个项目
              </Button>
            </Empty>
          </Card>
        )}
      </Layout.Content>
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
              placeholder="所有新会话都会读取这个目标"
            />
          </Form.Item>
          <Button htmlType="submit" type="primary" loading={busy}>
            创建项目
          </Button>
        </Form>
      </Modal>
    </Layout>
  );
}
createRoot(document.getElementById("root")!).render(
  <ConfigProvider locale={zhCN}>
    <QueryClientProvider client={client}>
      <App>
        <Console />
      </App>
    </QueryClientProvider>
  </ConfigProvider>,
);
