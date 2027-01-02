const css = `
.mb { max-width: 960px; margin: 0 auto; padding: 20px; display: flex; flex-direction: column; gap: 20px; }
.mb-head, .mb-row, .mb-meta, .mb-actions { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.mb-head, .mb-row { justify-content: space-between; }
.mb-head h1 { font-size: 20px; font-weight: 700; }
.mb-group { display: flex; flex-direction: column; gap: 8px; }
.mb-group h2 { font-size: 12px; font-weight: 600; color: var(--muted-foreground); }
.mb-card { border: 1px solid var(--border); border-left: 3px solid var(--mb-tone); border-radius: var(--radius); background: var(--card); padding: 12px 14px; display: flex; flex-direction: column; gap: 6px; }
.mb-name { font-weight: 600; min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.mb-meta { font-size: 12px; color: var(--muted-foreground); }
.mb-answer { font-size: 13px; white-space: pre-wrap; display: -webkit-box; -webkit-line-clamp: 4; -webkit-box-orient: vertical; overflow: hidden; }
.mb-error { font-size: 13px; color: var(--destructive); white-space: pre-wrap; }
.mb-form { display: flex; flex-direction: column; gap: 12px; }
.mb-pair { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.mb-field { display: flex; flex-direction: column; gap: 4px; font-size: 12px; min-width: 0; }
.mb-actions { justify-content: flex-end; }
`

const groups = [
  { title: "Ready", columns: ["ready"], tone: "var(--success)" },
  { title: "Needs you or a review", columns: ["needs_review", "validating"], tone: "var(--warning)" },
  { title: "Being built", columns: ["building"], tone: "var(--chart-1)" },
]

const places = [
  { value: "worktree", label: "A folder of its own" },
  { value: "docker", label: "A Docker container" },
]

/** @param {import("./ao-plugin.d.ts").ScreenAo} ao */
export default (ao) => {
  const { h, ui, React } = ao
  const { useState } = React
  ao.style(css)

  const Field = ({ label, children }) => h("div", { className: "mb-field" }, h("span", null, label), children)

  function Card({ worker, tone }) {
    const failed = worker.failed !== undefined
    const step = failed ? "Couldn't start" : worker.queuePosition ? `Waiting, number ${worker.queuePosition} in line` : worker.starting ? "Starting" : worker.step
    return h("article", { className: "mb-card", style: { "--mb-tone": failed ? "var(--destructive)" : tone }, "data-worker": worker.workerId },
      h("div", { className: "mb-row" },
        h("span", { className: "mb-name" }, worker.workerName),
        h("div", { className: "mb-meta" },
          h(ui.Badge, { variant: failed ? "error" : "neutral" }, step),
          h(ui.Button, { size: "sm", variant: "secondary", onClick: () => ao.openWorker(worker) }, "Open"))),
      h("div", { className: "mb-meta" },
        h("span", null, worker.agentName),
        worker.branch && h("span", null, worker.branch),
        worker.commits > 0 && h("span", null, `${worker.commits} ${worker.commits === 1 ? "commit" : "commits"}`),
        worker.prs.map((pr) => h("span", { key: pr.url }, `PR ${pr.number}: ${pr.state}, checks ${pr.ci}`))),
      failed
        ? h("p", { className: "mb-error" }, worker.failed || "No reason was given.")
        : worker.lastText && worker.status !== "working" && h("p", { className: "mb-answer" }, worker.lastText))
  }

  function NewWorker({ projectId, hostId, onClose }) {
    const computers = ao.useComputers()
    const [computer, setComputer] = useState(hostId ?? "")
    const projects = ao.useProjects(computer || undefined)
    const [chosenProject, setProject] = useState(projectId ?? "")
    const project = projects.some((one) => one.projectId === chosenProject) ? chosenProject : projects[0]?.projectId ?? ""
    const agents = ao.useAgents(computer || undefined)
    const [agent, setAgent] = useState("")
    const models = ao.useModels(agent, computer || undefined)
    const [model, setModel] = useState("")
    const [place, setPlace] = useState("")
    const [task, setTask] = useState("")
    const [state, setState] = useState({ busy: false, error: "" })

    const start = async () => {
      setState({ busy: true, error: "" })
      try {
        await ao.startWorker({ projectId: project, hostId: computer || undefined, prompt: task, agent, model, place: place || undefined })
        onClose()
      } catch (error) {
        setState({ busy: false, error: error.message })
      }
    }

    return h("div", { className: "mb-form" },
      h(Field, { label: "Task" }, h(ui.Textarea, { "aria-label": "Task", autoFocus: true, rows: 5, value: task, onChange: (event) => setTask(event.target.value) })),
      h("div", { className: "mb-pair" },
        computers.length > 0 && h(Field, { label: "Computer" }, h(ui.Select, { label: "Computer", value: computer, placeholder: "This computer", options: computers.map((one) => ({ value: one.hostId, label: one.name })), onChange: (next) => { setComputer(next); setAgent(""); setModel("") } })),
        h(Field, { label: "Project" }, h(ui.Select, { label: "Project", value: project, options: projects.map((one) => ({ value: one.projectId, label: one.name })), onChange: setProject })),
        h(Field, { label: "Agent" }, h(ui.Select, { label: "Agent", value: agent, placeholder: "The project's choice", options: agents.map((one) => ({ value: one.agent, label: one.name })), onChange: (next) => { setAgent(next); setModel("") } })),
        h(Field, { label: "Model" }, h(ui.Select, { label: "Model", value: model, placeholder: agent ? "The agent's default" : "The project's choice", options: models.map((one) => ({ value: one.model, label: one.name })), onChange: setModel })),
        h(Field, { label: "Place" }, h(ui.Select, { label: "Place", value: place, placeholder: "The project's choice", options: places, onChange: setPlace }))),
      state.error && h("p", { className: "mb-error", role: "alert" }, state.error),
      h("div", { className: "mb-actions" },
        h(ui.Button, { variant: "quiet", onClick: onClose }, "Cancel"),
        h(ui.Button, { disabled: !task.trim() || !project, loading: state.busy, onClick: start }, "Start worker")))
  }

  ao.replace("board", ({ projectId, hostId }) => {
    const workers = ao.useWorkers({ projectId, hostId })
    const [adding, setAdding] = useState(false)
    return h("div", { className: "mb" },
      h("div", { className: "mb-head" },
        h("h1", null, `${workers.length} ${workers.length === 1 ? "worker" : "workers"}`),
        h(ui.Button, { onClick: () => setAdding(true) }, h(ui.Icon, { name: "plus" }), "New worker")),
      groups.map(({ title, columns, tone }) => {
        const mine = workers.filter((worker) => columns.includes(worker.failed !== undefined || worker.status === "needs_input" ? "needs_review" : worker.column))
        return mine.length > 0 && h("section", { className: "mb-group", key: title },
          h("h2", null, `${title} (${mine.length})`),
          mine.map((worker) => h(Card, { key: worker.workerId, worker, tone })))
      }),
      h(ui.Dialog, { open: adding, onClose: () => setAdding(false), title: "New worker" },
        h(NewWorker, { projectId, hostId, onClose: () => setAdding(false) })))
  })
}
