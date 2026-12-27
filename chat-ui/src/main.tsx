import { createRoot } from 'react-dom/client'
import { App as AntApp, ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Chat } from './Chat'
import './style.css'

const client = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 3000,
      retry: 1,
      refetchOnWindowFocus: true,
    },
  },
})
createRoot(document.getElementById('root')!).render(
  <ConfigProvider
    locale={zhCN}
    theme={{
      token: {
        colorPrimary: '#1769df',
        colorInfo: '#1769df',
        colorSuccess: '#1769df',
        colorSuccessBg: '#edf4ff',
        colorLink: '#155fc9',
        colorText: '#18181b',
        colorTextSecondary: '#64646e',
        colorTextDescription: '#64646e',
        colorTextPlaceholder: '#797981',
        colorBorder: '#e1e1e5',
        colorBorderSecondary: '#e8e8eb',
        colorBgMask: 'rgb(18 18 22 / 18%)',
        controlItemBgActive: '#f1f1f3',
        controlItemBgActiveHover: '#eaeaee',
        borderRadius: 7,
        controlHeight: 32,
        fontFamily:
          'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif',
      },
      components: {
        Button: { primaryShadow: 'none', defaultShadow: 'none' },
        Select: { optionSelectedBg: '#f1f1f3', optionSelectedFontWeight: 500 },
        Tooltip: { colorBgSpotlight: '#18181b' },
      },
    }}
  >
    <QueryClientProvider client={client}>
      <AntApp>
        <Chat />
      </AntApp>
    </QueryClientProvider>
  </ConfigProvider>,
)
