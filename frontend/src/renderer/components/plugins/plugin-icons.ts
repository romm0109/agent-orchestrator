import {
	Activity, AlertTriangle, type AppIcon, Archive, Bell, BookOpen, Bot, Bug, Camera, ChartBar, Check, Clock, Cloud, Code2, Copy, Database, Download, Eye, File, Filter,
	Folder, GitBranch, GitMerge, GitPullRequest, Globe, House, Info, KeyRound, Link, List, Lock, Mail, MessageSquare, Minus, MoreHorizontal, Pause, Pencil, Pin,
	Play, Plug, Plus, CircleHelp, RefreshCw, Search, Send, Settings2, Share, WandSparkles, SquareTerminal, Star, Table2, Tag, Target, Trash2, Undo2, ArrowUpFromLine, User, Wrench, XIcon, Zap,
	CircleStop,
} from "@/components/app-icons";

const icons: Record<string, AppIcon> = {
	activity: Activity, alert: AlertTriangle, archive: Archive, bell: Bell, book: BookOpen, bot: Bot, branch: GitBranch, bug: Bug, camera: Camera, chart: ChartBar,
	chat: MessageSquare, check: Check, clock: Clock, cloud: Cloud, code: Code2, copy: Copy, database: Database, download: Download, edit: Pencil, eye: Eye, file: File,
	filter: Filter, flag: Target, folder: Folder, globe: Globe, home: House, info: Info, key: KeyRound, link: Link, list: List, lock: Lock, mail: Mail, merge: GitMerge,
	minus: Minus, more: MoreHorizontal, pause: Pause, pin: Pin, play: Play, plugin: Plug, plus: Plus, "pull-request": GitPullRequest, question: CircleHelp,
	refresh: RefreshCw, search: Search, send: Send, settings: Settings2, share: Share, sparkles: WandSparkles, star: Star, stop: CircleStop, table: Table2, tag: Tag,
	target: Target, terminal: SquareTerminal, trash: Trash2, undo: Undo2, upload: ArrowUpFromLine, user: User, wrench: Wrench, x: XIcon, zap: Zap,
};

export function pluginIcon(name: string | undefined): AppIcon {
	return (name && icons[name]) || Plug;
}
