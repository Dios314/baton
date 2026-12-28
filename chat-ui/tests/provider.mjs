#!/usr/bin/env node
// Offline agent for the browser test. Exercise Baton's native CLI contract.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'

const { event } = JSON.parse(readFileSync('.alwayson/turn.json'))
const cli = (...args) => execFileSync(process.env.BATON_CLI_PATH, args)
const reply = (text) => cli('message', 'send', '--text', text)
const text = event.payload.text || ''
if (text === '第一条消息') {
  assert.equal(process.argv[process.argv.indexOf('--model') + 1], 'test-model')
  assert.equal(process.argv[process.argv.indexOf('--effort') + 1], 'high')
}
if (event.type === 'question.answered') {
  assert.equal(event.payload.answers[0].text, '每秒 50 次')
  reply('已更新验收标准。')
} else if (text === '请确认测试范围') {
  cli('question', 'ask', '--title', '目标吞吐量是多少？')
} else if (text.includes('[Baton 附件 · v1]')) {
  const files = JSON.parse(text.split('\n').at(-1))
  const file = files[0]
  const content = file.paths.map((p) => readFileSync(p, 'utf8')).join('')
  if (file.encoding === 'utf8') {
    assert.equal(content, 'endpoint,p95\n/search,320\n/orders,149\n')
    writeFileSync(
      'artifacts/performance.md',
      '# 接口性能分析\n\n需要优先处理搜索接口。当前 P95 为 320 ms，目标为 200 ms。\n\n建议记录慢查询、补充索引，并在同一负载下复测。\n',
    )
    reply(
      '已分析 **2 个接口**，其中搜索接口的 P95 延迟超出目标 120 ms。\n\n| 接口 | P95 | 目标 | 结论 |\n| --- | --- | --- | --- |\n| `/search` | 320 ms | 200 ms | 需要优化 |\n| `/orders` | 149 ms | 200 ms | 达标 |\n\n建议先检查搜索查询的索引命中率，再用相同负载复测。详细分析已整理到报告中。',
    )
  } else {
    assert.deepEqual(Buffer.from(content, 'base64'), Buffer.alloc(1700000, 237))
    assert.equal(event.images[0].name, '结果.png')
    reply('图片和二进制文件校验通过。')
  }
} else if (text === '整理一份复测清单。') {
  writeFileSync('artifacts/retest.md', '# 复测清单\n\n- 确认测试数据\n- 复测两个接口\n')
  reply('已整理复测清单，包含数据准备和两个接口的验收步骤。')
} else if (text === '回归检查') {
  reply(
    '结果安全。<img src="/tracking" onerror="alert(1)"><script>alert(2)</script>[危险链接](javascript:alert(3))',
  )
} else if (text === '设计发布流程') {
  writeFileSync('artifacts/release.md', '# 发布说明')
  reply('已整理发布步骤。')
} else {
  reply('已收到项目 ' + event.project_id + ' 的消息。')
}
console.log(
  process.env.BATON_AGENT === 'codex'
    ? '{"type":"turn.completed"}'
    : '{"type":"result","subtype":"success","result":"ok"}',
)
