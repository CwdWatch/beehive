import { useEffect, useState } from "react";
import { wire, type ConnectionStatus } from "./client";

export function useConnectionStatus(): ConnectionStatus {
  const [status, setStatus] = useState<ConnectionStatus>(wire.status);
  useEffect(() => wire.onStatus(setStatus), []);
  return status;
}
