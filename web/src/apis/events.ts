import { http } from './request'

export interface EventTicketResponse {
  ticket: string
  expires_at: string
}

export function issueEventTicket(): Promise<EventTicketResponse> {
  return http.post<EventTicketResponse>('/events/tickets')
}
