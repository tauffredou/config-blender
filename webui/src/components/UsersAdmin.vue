<script setup lang="ts">
import { computed, ref } from "vue"
import { toast } from "vue-sonner"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { api } from "@/lib/api"
import { notifyError } from "@/lib/notify"
import type { Role, User } from "@/lib/types"
import { useAuth } from "@/composables/useAuth"

const { username: currentUsername } = useAuth()
const users = ref<User[]>([])
const loading = ref(false)

const roles: Role[] = ["admin", "source-manager", "contributor", "read"]

const newKind = ref<"human" | "service">("human")
const newUsername = ref("")
const newPassword = ref("")
const newRole = ref<Role>("contributor")
const adding = ref(false)

// Per-row role-select in-flight state, keyed by username, so one row's
// "saving" state never visually blocks the others.
const updatingRole = ref<Record<string, boolean>>({})
const deleting = ref<Record<string, boolean>>({})
const rotating = ref<Record<string, boolean>>({})

// A freshly generated API key is shown exactly once (create or rotate) —
// the backend never returns it again, so this dialog is the only chance to
// copy it.
const revealedKey = ref<{ username: string; apiKey: string } | null>(null)
const revealOpen = computed({
  get: () => revealedKey.value !== null,
  set: (open: boolean) => {
    if (!open) revealedKey.value = null
  },
})

async function copyKey() {
  if (!revealedKey.value) return
  try {
    await navigator.clipboard.writeText(revealedKey.value.apiKey)
    toast.success("Key copied to clipboard.")
  } catch (e) {
    notifyError("Copy failed", e)
  }
}

async function load() {
  loading.value = true
  try {
    const data = await api.listUsers()
    users.value = data.users
  } catch (e) {
    notifyError("Failed to load users", e)
  } finally {
    loading.value = false
  }
}
load()

async function changeRole(user: User, role: Role) {
  if (role === user.role) return
  const previous = user.role
  updatingRole.value[user.username] = true
  try {
    await api.updateUser(user.username, { role })
    user.role = role
    toast.success(`Role of "${user.username}" updated.`)
  } catch (e) {
    user.role = previous
    notifyError("Role update failed", e)
  } finally {
    updatingRole.value[user.username] = false
  }
}

async function remove(user: User) {
  if (user.username === currentUsername.value) return
  deleting.value[user.username] = true
  try {
    await api.deleteUser(user.username)
    toast.success(`Account "${user.username}" deleted.`)
    await load()
  } catch (e) {
    notifyError("Delete failed", e)
  } finally {
    deleting.value[user.username] = false
  }
}

async function rotate(user: User) {
  rotating.value[user.username] = true
  try {
    const result = await api.rotateServiceAccountKey(user.username)
    revealedKey.value = { username: user.username, apiKey: result.apiKey }
    toast.success(`Key for "${user.username}" regenerated — the old one is invalid immediately.`)
  } catch (e) {
    notifyError("Key rotation failed", e)
  } finally {
    rotating.value[user.username] = false
  }
}

async function add() {
  const username = newUsername.value.trim()
  if (!username) return

  adding.value = true
  try {
    if (newKind.value === "service") {
      const result = await api.createServiceAccount(username, newRole.value)
      revealedKey.value = { username, apiKey: result.apiKey }
    } else {
      if (!newPassword.value) return
      await api.createUser(username, newPassword.value, newRole.value)
      toast.success(`User "${username}" created.`)
    }
    newUsername.value = ""
    newPassword.value = ""
    newRole.value = "contributor"
    await load()
  } catch (e) {
    notifyError("Create failed", e)
  } finally {
    adding.value = false
  }
}
</script>

<template>
  <div class="space-y-4">
    <div>
      <h2 class="text-lg font-semibold">Users</h2>
      <p class="text-sm text-muted-foreground">
        Named accounts, each with a role (admin, source-manager, contributor, read). Admins only.
        A human account signs in with a password (session); a service account authenticates with
        an API key sent as <code>Authorization: Bearer</code> on every request, with no session —
        the same role model applies to both. There is no shared credential: every call is
        attributed to a named account.
      </p>
    </div>

    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Account</TableHead>
          <TableHead>Type</TableHead>
          <TableHead>Role</TableHead>
          <TableHead>Created</TableHead>
          <TableHead class="text-right">Actions</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <TableRow v-for="user in users" :key="user.username">
          <TableCell class="font-mono text-xs">{{ user.username }}</TableCell>
          <TableCell class="text-xs text-muted-foreground">
            {{ user.kind === "service" ? "service" : "human" }}
          </TableCell>
          <TableCell>
            <select
              :value="user.role"
              :disabled="updatingRole[user.username]"
              class="dark:bg-input/30 border-input focus-visible:border-ring focus-visible:ring-ring/50 h-7 rounded-lg border bg-transparent px-2 text-xs outline-none focus-visible:ring-3"
              @change="changeRole(user, ($event.target as HTMLSelectElement).value as Role)"
            >
              <option v-for="r in roles" :key="r" :value="r">{{ r }}</option>
            </select>
          </TableCell>
          <TableCell class="text-xs text-muted-foreground">{{ new Date(user.createdAt).toLocaleString() }}</TableCell>
          <TableCell class="text-right space-x-2">
            <Button
              v-if="user.kind === 'service'"
              variant="outline"
              size="sm"
              :disabled="rotating[user.username]"
              @click="rotate(user)"
            >
              {{ rotating[user.username] ? "…" : "Regenerate key" }}
            </Button>
            <Button
              variant="destructive"
              size="sm"
              :disabled="user.username === currentUsername || deleting[user.username]"
              :title="user.username === currentUsername ? 'You cannot delete your own account.' : undefined"
              @click="remove(user)"
            >
              Delete
            </Button>
          </TableCell>
        </TableRow>
        <TableRow v-if="!loading && users.length === 0">
          <TableCell colspan="5" class="text-sm text-muted-foreground">No accounts registered.</TableCell>
        </TableRow>
      </TableBody>
    </Table>

    <div class="space-y-3 rounded-md border p-3">
      <Tabs v-model="newKind">
        <TabsList>
          <TabsTrigger value="human">Human account</TabsTrigger>
          <TabsTrigger value="service">Service account</TabsTrigger>
        </TabsList>

        <TabsContent value="human">
          <div class="flex items-end gap-2 pt-2">
            <div class="flex-1 space-y-1">
              <Label class="text-xs text-muted-foreground">Username</Label>
              <Input v-model="newUsername" placeholder="alice" class="h-8 text-sm" />
            </div>
            <div class="flex-1 space-y-1">
              <Label class="text-xs text-muted-foreground">Password</Label>
              <Input v-model="newPassword" type="password" class="h-8 text-sm" autocomplete="off" />
            </div>
            <div class="flex-1 space-y-1">
              <Label class="text-xs text-muted-foreground">Role</Label>
              <select
                v-model="newRole"
                class="dark:bg-input/30 border-input focus-visible:border-ring focus-visible:ring-ring/50 h-8 w-full rounded-lg border bg-transparent px-2 text-sm outline-none focus-visible:ring-3"
              >
                <option v-for="r in roles" :key="r" :value="r">{{ r }}</option>
              </select>
            </div>
          </div>
        </TabsContent>

        <TabsContent value="service">
          <div class="flex items-end gap-2 pt-2">
            <div class="flex-1 space-y-1">
              <Label class="text-xs text-muted-foreground">Service account name</Label>
              <Input v-model="newUsername" placeholder="ci-bot" class="h-8 text-sm" />
            </div>
            <div class="flex-1 space-y-1">
              <Label class="text-xs text-muted-foreground">Role</Label>
              <select
                v-model="newRole"
                class="dark:bg-input/30 border-input focus-visible:border-ring focus-visible:ring-ring/50 h-8 w-full rounded-lg border bg-transparent px-2 text-sm outline-none focus-visible:ring-3"
              >
                <option v-for="r in roles" :key="r" :value="r">{{ r }}</option>
              </select>
            </div>
          </div>
          <p class="pt-2 text-xs text-muted-foreground">
            No password: an API key is generated on creation and shown only once.
          </p>
        </TabsContent>
      </Tabs>

      <div class="flex justify-end gap-2">
        <Button
          :disabled="!newUsername.trim() || (newKind === 'human' && !newPassword) || adding"
          @click="add"
        >
          {{ adding ? "Creating…" : "Create" }}
        </Button>
      </div>
    </div>

    <Dialog v-model:open="revealOpen">
      <DialogContent>
        <DialogHeader>
          <DialogTitle>API key for "{{ revealedKey?.username }}"</DialogTitle>
          <DialogDescription>
            Copy it now: it will never be shown again. If you lose it, regenerate a new key from
            this page (the old one becomes invalid immediately).
          </DialogDescription>
        </DialogHeader>
        <Input :model-value="revealedKey?.apiKey" readonly class="font-mono text-xs" @focus="($event.target as HTMLInputElement).select()" />
        <DialogFooter>
          <Button variant="secondary" @click="revealOpen = false">Close</Button>
          <Button @click="copyKey">Copy</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </div>
</template>
