import { chromium } from "playwright-core";
import assert from "node:assert/strict";
import path from "node:path";
import { existsSync, readFileSync } from "node:fs";
const url = process.argv[2];
if (!url) throw Error("Run make e2e from the project root");
const exe =
  process.env.CHROMIUM_PATH ||
  ["/usr/bin/chromium", "/usr/bin/google-chrome"].find(existsSync);
const browser = await chromium.launch({ executablePath: exe });
try {
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 970 } });
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(msg.text());
    });
    page.setDefaultTimeout(10000);
    const text = (v) => page.getByText(v, { exact: true }).first();
    const click = (v) => text(v).click();
    const button = (v) =>
      page.getByRole("button", { name: v, exact: true }).first();
    const sidebar = async () => {
      if (width < 992) await button("工作区菜单").click();
    };
    const navigate = async (v) => {
      await sidebar();
      await page
        .getByRole("menuitem", { name: v, exact: true })
        .first()
        .click();
    };
    const snap = async (name) => {
      if (process.env.SCREEN_DIR)
        await page.screenshot({
          path: path.join(process.env.SCREEN_DIR, name + "-" + width + ".png"),
          fullPage: true,
        });
    };
    try {
      await page.goto(url);
      await button("新建项目").click();
      await page.getByLabel("项目名称").fill("采购核价 " + width);
      await page.getByLabel("项目目标").fill("确认口径并写入对照表");
      await click("创建项目");
      await page.getByRole("heading", { name: "采购核价 " + width }).waitFor();
      await click("报价演示");
      await text("提交答案").waitFor();
      assert.equal(await page.locator("input[type=radio]:checked").count(), 0);
      await click("提交答案");
      await page.getByText(/请回答「对照表/).waitFor();
      await page.reload();
      await text("提交答案").waitFor();
      await snap("question");
      const box = await text("提交答案").boundingBox();
      assert.ok(box && box.y < 970);
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
        true,
      );
      await click("只计货款 8800 元");
      await click("提交答案");
      await page.getByText(/已按「只计货款」写入 8800 元/).waitFor();
      await page.locator(".artifact").getByText("8,800").first().waitFor();
      assert.equal(await page.locator(".artifact").count(), 1);
      await button("暂停").click();
      await button("恢复").waitFor();
      await button("恢复").click();
      await button("暂停").waitFor();
      await snap("result");
      await click("报价演示");
      await text("提交答案").waitFor();
      await click("关闭问题");
      await page
        .locator(".ant-popconfirm")
        .getByRole("button", { name: /确.*定|O.*K/ })
        .click();
      await text("已关闭").waitFor();
      await navigate("定时器");
      await click("添加跟进");
      await page.getByLabel("跟进内容").fill("次日核价");
      await page.keyboard.press("Escape");
      await navigate("执行记录");
      await text("demo").waitFor();
      await navigate("项目文件");
      await click("artifacts/comparison.csv");
      await page.getByText(/T42,只计货款,8800,8800,350/).waitFor();
      await page.keyboard.press("Escape");
      await navigate("收件箱");
      await sidebar();
      await button("新建线程").click();
      await page.getByLabel("线程名").fill("test-" + width);
      await click("进入线程");
      await page.locator(".ant-sender textarea").first().fill("独立线程");
      await button("发送").click();
      await page.getByText(/离线演示已收到「独立线程」/).waitFor();
      assert.equal(await page.locator(".artifact").count(), 0);
      await sidebar();
      await page.getByRole("menuitem", { name: "主线程" }).click();
      await page.locator(".artifact").waitFor();
      // A later run replaces the current CSV at the same path.
      await click("报价演示");
      await click("含运费 9150 元");
      await click("提交答案");
      const latest = page
        .locator(".conversation-item")
        .filter({ hasText: "已按「含运费」写入 9150 元" });
      await latest.locator(".artifact").getByText("9,150").first().waitFor();
      assert.equal(await page.locator(".artifact").count(), 1);
      const [download] = await Promise.all([
        page.waitForEvent("download"),
        latest.getByRole("button", { name: "下载", exact: true }).click(),
      ]);
      assert.equal(download.suggestedFilename(), "comparison.csv");
      assert.match(
        readFileSync(await download.path(), "utf8"),
        /T42,含运费,9150,8800,350/,
      );
      assert.deepEqual(errors, []);
      console.log("Quote and CSV passed at " + width + " px.");
    } catch (e) {
      await snap("failure");
      console.error(errors, await page.locator("body").innerText());
      throw e;
    } finally {
      await page.close();
    }
  }
} finally {
  await browser.close();
}
