export const PROTOCOL_VERSION = "1";

export interface PluginRequest {
  id: string;
  protocol_version: string;
  file_key?: string;
  op: string;
  args?: Record<string, any>;
  timeout_ms?: number;
}

export interface PluginError {
  code: string;
  message: string;
  hint?: string;
  next_action?: string;
  rollback?: RollbackReport;
}

export interface PluginResponse {
  id: string;
  protocol_version: string;
  ok: boolean;
  data?: unknown;
  error?: PluginError;
}

export interface RollbackReport {
  status: "complete" | "partial";
  removed_nodes: number;
  failed_node_ids: string[];
  untracked_mutation_warning: boolean;
}

export interface ExecuteResult {
  ok: boolean;
  result?: unknown;
  created: Array<{ id: string; name: string; type: string; width?: number; height?: number }>;
  warnings: string[];
  rolled_back_count: number;
  rollback?: RollbackReport;
  next_action?: string;
  error?: PluginError;
}
