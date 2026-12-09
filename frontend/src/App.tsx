import { AuthPage } from './features/auth/AuthPage'
import { WorkspacePage } from './features/chat/WorkspacePage'
import { useAuthStore } from './stores/authStore'

export function App() {
  const user = useAuthStore((state) => state.session?.user)
  const generation = useAuthStore((state) => state.generation)
  return user ? <WorkspacePage key={generation} user={user} generation={generation} /> : <AuthPage />
}
