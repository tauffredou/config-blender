import { toast } from "vue-sonner"
import { SessionExpiredError } from "./api"

// notifyError reports a failed API call as an error toast — except an
// expired session, which useAuth already handles by returning to the
// login screen (one notice there, not one broken-looking toast per
// in-flight request).
export function notifyError(title: string, e: unknown) {
  if (e instanceof SessionExpiredError) return
  toast.error(title, { description: (e as Error).message })
}
