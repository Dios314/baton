import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { chmod, copyFile, mkdtemp, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { resolve } from 'node:path'
import { once } from 'node:events'
import { createInterface } from 'node:readline'
import { chromium } from 'playwright'
import { checkQueue } from './queue.mjs'

const folder = await mkdtemp(resolve(tmpdir(), 'baton-chat-'))
const provider = resolve(folder, 'test-provider.mjs')
const env = {
  HOME: folder,
  PATH: process.env.PATH,
  ALWAYSON_CODEX_BIN: provider,
  ALWAYSON_CLAUDE_BIN: provider,
  ALWAYSON_CODEBUDDY_BIN: provider,
  ALWAYSON_AO_BIN: resolve('../bin/baton'),
}
const processes = []
async function launch(name, ...args) {
  const child = spawn(resolve('../bin', name), ['-addr', '127.0.0.1:0', ...args], {
    env,
    stdio: ['ignore', 'ignore', 'pipe'],
  })
  processes.push(child)
  const lines = createInterface({ input: child.stderr })
  const [line] = await once(lines, 'line', { signal: AbortSignal.timeout(8000) })
  const url = line.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
  assert.ok(url, line)
  return url
}
const errors = []
let browser, page
try {
  await copyFile('tests/provider.mjs', provider)
  await chmod(provider, 0o700)
  const api =
    (await launch(
      'batond',
      '-agent',
      'codex',
      '-long-work',
      '-data',
      resolve(folder, 'data'),
      '-session-timeout',
      '15s',
    )) + '/api'
  const url = await launch('baton-chat', '-api', api, '-dist', resolve('dist'))
  const create = async (path, data) => {
    const response = await fetch(api + '/' + path, {
      method: 'POST',
      body: JSON.stringify(data),
      headers: { 'Content-Type': 'application/json' },
    })
    assert.equal(response.status, 200, await response.text())
  }
  for (const [project_id, title] of [
    ['atlas', 'Atlas 服务平台'],
    ['river', 'River 客户端'],
  ]) {
    await create('projects', { project_id, title, goal: '测试 Chat 页面' })
  }
  for (const [project, thread_id, agent, text] of [
    ['river', 'review', 'codex', '检查移动端布局'],
    ['atlas', 'release', 'claude', '设计发布流程'],
    ['atlas', 'db', 'codex', '梳理数据库迁移方案'],
    ['atlas', 'cache', 'codebuddy', '缓存策略与失效处理'],
    ['atlas', 'review', 'claude', '评审 API 变更'],
  ]) {
    await create('projects/' + project + '/chat', { thread_id, text, agent, key: thread_id })
  }
  browser = await chromium.launch()
  page = await browser.newPage({ viewport: { width: 1360, height: 884 }, locale: 'zh-CN' })
  page.setDefaultTimeout(11000)
  page.on('pageerror', (e) => errors.push(e.stack || e.message))
  page.on('console', (msg) => {
    if (msg.type() === 'error' && !msg.text().includes('409 (Conflict)'))
      errors.push(msg.text().slice(0, 220))
  })
  page.on('response', async (res) => {
    if (res.status() >= 400 && res.status() !== 409)
      console.error(res.status(), res.url(), (await res.text()).slice(0, 200))
  })
  const byText = (text) => page.getByText(text, { exact: true }).first()
  const button = (name) => page.getByRole('button', { name, exact: true }).first()
  const chat = page.locator('.editor textarea')
  const send = async (text) => {
    await chat.fill(text)
    await button('发送').click()
  }
  const pick = async (files) => page.locator('input[type=file]').setInputFiles(files)
  const shot = async (name) => {
    if (!process.env.BATON_CHAT_SCREENSHOTS) return
    await page.mouse.move(0, 0)
    await page.evaluate(() => document.fonts.ready)
    await page.screenshot({
      path: resolve(process.env.BATON_CHAT_SCREENSHOTS, name + '.png'),
      animations: 'disabled',
    })
  }
  const download = async (locator, name) => {
    const [file] = await Promise.all([page.waitForEvent('download'), locator.click()])
    assert.equal(file.suggestedFilename(), name)
    return readFile(await file.path())
  }
  // Exercise the cross-site navigation headers a pasted URL would omit.
  const external = 'http://localhost/link'
  await page.route(external, (route) =>
    route.fulfill({
      contentType: 'text/html',
      body: `<a href="${url}/?project=atlas&session=review">Open chat</a>`,
    }),
  )
  await page.goto(external)
  await page.getByRole('link', { name: 'Open chat' }).click()
  assert.equal(new URL(page.url()).searchParams.get('session'), 'review')
  await byText('已收到项目 atlas 的消息。').waitFor()
  assert.equal(await page.locator('.timeline .artifact-card').count(), 0)
  await button('新建会话').click()
  const csv = {
    name: '接口延迟.csv',
    mimeType: 'text/csv',
    buffer: Buffer.from('endpoint,p95\n/search,320\n/orders,149\n'),
  }
  await pick([csv])
  await button('移除 接口延迟.csv').waitFor()
  // Fail the chat POST once, after uploading, then retry the exact draft.
  const sent = []
  await page.route('**/api/projects/atlas/chat', async (route) => {
    sent.push(route.request().postDataJSON())
    if (sent.length === 1) await route.fulfill({ status: 409, json: { error: '模拟冲突' } })
    else await route.continue()
  })
  await send('分析接口延迟，生成一份性能报告')
  await page.getByText(/发送失败/).waitFor()
  assert.equal(await chat.inputValue(), '分析接口延迟，生成一份性能报告')
  await button('移除 接口延迟.csv').waitFor()
  await button('发送').click()
  await button('预览 performance.md').waitFor()
  assert.equal(sent.length, 2)
  assert.deepEqual(sent[0], sent[1])
  await page.unroute('**/api/projects/atlas/chat')
  const saved = page.url()
  const thread = new URL(saved).searchParams.get('session')
  assert.match(thread, /^chat-/)
  await page.reload()
  await button('预览 performance.md').waitFor()
  await shot('preview')
  assert.deepEqual(
    await download(page.getByRole('link', { name: '下载 接口延迟.csv' }), csv.name),
    csv.buffer,
  )
  assert.match(
    (await download(button('下载 performance.md'), 'performance.md')).toString(),
    /P95 为 320 ms/,
  )
  await button('预览 performance.md').click()
  await byText('接口性能分析').waitFor()
  await page.keyboard.press('Escape')
  await button('查看产物').click()
  const drawer = page.getByRole('dialog').filter({ hasText: '项目全部' })
  await drawer.getByText('本次会话 · 1').waitFor()
  assert.equal(await drawer.getByText('release').count(), 0)
  await drawer.getByText('项目全部 · 2').click()
  await drawer.getByRole('button', { name: '预览 release.md' }).waitFor()
  await shot('artifacts')
  await page.keyboard.press('Escape')
  await send('整理一份复测清单。')
  await button('预览 retest.md').waitFor()
  assert.equal(page.url(), saved)
  await page.waitForFunction(() => {
    const el = document.querySelector('.transcript')
    return el.scrollHeight - el.clientHeight - el.scrollTop < 3
  })
  async function checkReadingColumn() {
    const log = await page.locator('.timeline').boundingBox()
    const composer = await page.locator('.editor').boundingBox()
    assert.ok(Math.abs(log.x - composer.x) < 1 && Math.abs(log.width - composer.width) < 1)
    assert.ok(await page.locator('.transcript').evaluate((el) => el.scrollWidth <= el.clientWidth))
  }
  await checkReadingColumn()
  await shot('chat')
  await button('收起侧栏').click()
  await button('展开侧栏').waitFor()
  await checkReadingColumn()
  await button('展开侧栏').click()
  await button('收起侧栏').waitFor()
  await page.setViewportSize({ width: 390, height: 844 })
  await button('展开侧栏').waitFor()
  await page.waitForFunction(() => {
    const el = document.querySelector('.transcript')
    return el.scrollHeight - el.clientHeight - el.scrollTop < 3
  })
  await checkReadingColumn()
  assert.equal(await page.locator('.trail .context').innerText(), 'Atlas 服务平台')
  await shot('mobile')
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await button('展开侧栏').click()
  await page.getByPlaceholder('搜索会话').fill('评审')
  await page.locator('.session-item').filter({ hasText: '评审' }).click()
  await byText('已收到项目 atlas 的消息。').waitFor()
  await page.setViewportSize({ width: 1360, height: 884 })
  await chat.fill('草稿，切换项目后应保留')
  await page.locator('.project-picker').click()
  await byText('River 客户端').click()
  await byText('已收到项目 river 的消息。').waitFor()
  assert.match(page.url(), /project=river&session=review/)
  assert.equal(await page.locator('.transcript').count(), 1)
  assert.equal(await byText('已收到项目 atlas 的消息。').count(), 0)
  assert.equal(await chat.inputValue(), '')
  await page.goBack()
  await byText('已收到项目 atlas 的消息。').waitFor()
  assert.equal(await chat.inputValue(), '草稿，切换项目后应保留')
  await button('新建会话').click()
  assert.equal(await page.locator('.transcript').count(), 0)
  await shot('welcome')
  await button('检查最新产物').click()
  assert.match(await chat.inputValue(), /检查最新的项目产物/)
  assert.equal(new URL(page.url()).searchParams.get('session'), '')
  await chat.fill('')
  const binary = {
    name: '样例.bin',
    mimeType: 'application/octet-stream',
    buffer: Buffer.alloc(1700000, 237),
  }
  const image = {
    name: '结果.png',
    mimeType: 'image/png',
    buffer: await page.screenshot({ clip: { x: 0, y: 0, width: 60, height: 46 } }),
  }
  await pick([binary, image])
  await button('移除 结果.png').waitFor()
  await button('发送').click()
  await byText('图片和二进制文件校验通过。').waitFor()
  assert.notEqual(new URL(page.url()).searchParams.get('session'), thread)
  assert.deepEqual(
    await download(page.getByRole('link', { name: '下载 样例.bin' }), binary.name),
    binary.buffer,
  )
  assert.ok(await page.getByAltText(image.name).evaluate((i) => i.naturalWidth === 60))
  await send('请确认测试范围')
  await page.getByPlaceholder('填写回答').fill('每秒 50 次')
  await button('提交回答').click()
  await byText('已更新验收标准。').waitFor()
  await send('回归检查')
  await page.locator('.md').filter({ hasText: '结果安全' }).waitFor()
  assert.equal(await page.locator('.md img, .md script, .md a[href^="javascript"]').count(), 0)
  // Start from an empty project, change agents, and send a third, independent thread.
  await button('新建项目').click()
  await page.getByLabel('项目名称').fill('测试新项目')
  await page.getByLabel('项目目标').fill('独立于 Atlas 和 River 的会话')
  await button('创建并开始对话').click()
  await page.getByText('还没有会话').waitFor()
  assert.equal(await page.locator('.transcript').count(), 0)
  const newID = new URL(page.url()).searchParams.get('project')
  assert.match(newID, /^p-/)
  await page.locator('.agent-picker').click()
  await page.locator('.ant-select-item-option-content').filter({ hasText: 'Claude Code' }).first().click()
  await page.getByRole('heading', { name: '与 Claude Code 对话' }).waitFor()
  assert.equal(await chat.getAttribute('placeholder'), '发消息给 Claude Code…')
  await page.route('**/api/agents/models?*', (route) =>
    route.fulfill({
      json: [
        {
          name: 'claude',
          models: [
            { id: 'test-model', label: 'Test Model', efforts: ['high'] },
            { id: 'basic', efforts: [] },
          ],
          efforts: ['low'],
        },
      ],
    }),
  )
  const choose = async (picker, label) => {
    await page.locator('.' + picker + '-picker').click()
    await page
      .locator('.ant-select-dropdown:visible .ant-select-item-option-content')
      .filter({ hasText: label })
      .first()
      .click()
  }
  await choose('model', 'Test Model')
  await choose('effort', '思考 · high')
  await choose('model', 'basic')
  assert.ok(!(await page.locator('.effort-picker').innerText()).includes('high'))
  await page.locator('.effort-picker').click()
  await byText('暂无可选强度').waitFor()
  await page.keyboard.press('Escape')
  await choose('model', 'Test Model')
  await choose('effort', '思考 · high')
  await pick([csv])
  await button('移除 接口延迟.csv').click()
  assert.equal(await button('移除 接口延迟.csv').count(), 0)
  await chat.fill('第一条消息')
  await chat.press('Enter')
  await byText('已收到项目 ' + newID + ' 的消息。').waitFor()
  assert.equal(await page.locator('.reply strong').first().innerText(), 'Claude Code')
  assert.equal(await page.locator('.uploaded').count(), 0)
  await page.reload()
  await page.locator('.model-picker').filter({ hasText: 'test-model' }).waitFor()
  await page.locator('.effort-picker').filter({ hasText: 'high' }).waitFor()
  await checkQueue(page, url, { button, chat, choose, pick, send, shot, csv, image })
  assert.deepEqual(errors, [])
  console.log(
    'PASS project/session isolation, history, files, artifacts, resume, mobile, questions, Markdown and queue',
  )
} catch (e) {
  console.error('browser errors', errors)
  if (page) {
    console.error(
      page.url(),
      (
        await page
          .locator('body')
          .innerText({ timeout: 2000 })
          .catch(() => '')
      ).slice(-1100),
    )
    if (process.env.BATON_CHAT_SCREENSHOTS)
      await page.screenshot({ path: resolve(process.env.BATON_CHAT_SCREENSHOTS, 'error.png') })
  }
  throw e
} finally {
  await browser?.close()
  for (const child of processes.reverse()) {
    if (child.exitCode == null && child.signalCode == null) {
      const stopped = once(child, 'exit')
      child.kill()
      await stopped
    }
  }
  await rm(folder, { recursive: true, force: true })
}
