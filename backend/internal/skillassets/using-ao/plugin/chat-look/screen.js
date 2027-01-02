const css = `
.cl-message { border-left: 3px solid var(--chart-2); border-radius: var(--radius); padding: 10px 14px; background: color-mix(in srgb, var(--chart-2) 8%, transparent); }
.cl-message[data-role="user"] { border-left-color: var(--chart-1); background: color-mix(in srgb, var(--chart-1) 12%, transparent); }
.cl-message[data-role="user"] .items-end { align-items: flex-start; }
.cl-message[data-role="user"] .justify-end { justify-content: flex-start; }
.cl-head { display: flex; justify-content: space-between; gap: 12px; margin-bottom: 6px; font-size: 12px; color: var(--muted-foreground); }
.cl-name { font-weight: 600; color: var(--foreground); }
`

const time = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" })

/** @param {import("./ao-plugin.d.ts").ScreenAo} ao */
export default (ao) => {
  const { h } = ao
  ao.style(css)

  ao.replace("chat.message", ({ message, original }) =>
    h("div", { className: "cl-message", "data-role": message.role },
      h("div", { className: "cl-head" },
        h("span", { className: "cl-name" }, message.role === "user" ? "You" : "Agent"),
        h("time", { dateTime: message.createdAt }, message.streaming ? "writing…" : time.format(new Date(message.createdAt)))),
      original))
}
