import { http } from './request'
import type {
  CreateDepartmentRequest,
  Department,
  UpdateDepartmentRequest,
} from './types'

interface DepartmentListResponse {
  items: Department[]
  total: number
}

export async function listDepartments(): Promise<Department[]> {
  const data = await http.get<DepartmentListResponse>('/departments')
  return data.items ?? []
}

export function getDepartment(id: number): Promise<Department> {
  return http.get<Department>(`/departments/${id}`)
}

export function createDepartment(body: CreateDepartmentRequest): Promise<Department> {
  return http.post<Department>('/departments', body)
}

export function updateDepartment(id: number, body: UpdateDepartmentRequest): Promise<Department> {
  return http.put<Department>(`/departments/${id}`, body)
}

export function deleteDepartment(id: number): Promise<void> {
  return http.delete<void>(`/departments/${id}`)
}
