import { getAgentDir } from "@earendil-works/pi-coding-agent";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { installChatVault } from "./chat-vault/install.ts";

export default function chatVault(pi: ExtensionAPI) { installChatVault(pi, process.env, getAgentDir()); }
