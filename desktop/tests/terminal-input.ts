import { expect, type Locator, type Page } from "@playwright/test";

export async function currentTerminalText(pane: Locator): Promise<string> {
  return pane.locator(".xterm-accessibility-tree").innerText();
}

export async function typeNativeDraft(_page: Page, pane: Locator, text: string) {
  const input = pane.locator("textarea.xterm-helper-textarea");
  await input.focus();
  await expect(input).toBeFocused();
  await input.evaluate((element, value) => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/plain", value);
    element.dispatchEvent(
      new ClipboardEvent("paste", {
        clipboardData,
        bubbles: true,
        cancelable: true,
      }),
    );
  }, text);
  try {
    await expect
      .poll(
        async () =>
          (await currentTerminalText(pane))
            .replace(/^[\s┃│]+/gm, "")
            .replace(/\s+/g, "")
            .includes(text.replace(/\s+/g, "")),
        {
          timeout: 10000,
          message:
            "The complete new draft must be visible in current terminal rows before submission",
        },
      )
      .toBe(true);
  } catch (error) {
    throw new Error(
      `Draft input failed. Current terminal rows: ${JSON.stringify(await currentTerminalText(pane))}`,
      { cause: error },
    );
  }
}
