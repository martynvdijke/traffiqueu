export class ApiError extends Error {
    readonly status: number;

    constructor(message: string, status: number) {
        super(message);
        this.name = 'ApiError';
        this.status = status;
    }
}

interface ApiOptions {
    method?: string;
    body?: unknown;
}

function defaultMessage(status: number): string {
    switch (status) {
        case 400:
            return 'The request was not valid.';
        case 401:
            return 'You need to sign in to continue.';
        case 403:
            return 'You are not allowed to do that.';
        case 404:
            return 'That item could not be found.';
        case 502:
            return 'An upstream service is unavailable right now.';
        case 503:
            return 'The service is not configured for this request.';
        default:
            return `Request failed (HTTP ${status}).`;
    }
}

export function apiErrorMessage(err: unknown): string {
    if (err instanceof ApiError) return err.message;
    if (err instanceof Error) return err.message;
    return 'Something went wrong. Please try again.';
}

export async function api<T>(url: string, options: ApiOptions = {}): Promise<T> {
    const headers: Record<string, string> = { Accept: 'application/json' };
    const init: RequestInit = {
        method: options.method ?? 'GET',
        headers,
        credentials: 'same-origin',
    };
    if (options.body !== undefined) {
        headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(options.body);
    }

    let res: Response;
    try {
        res = await fetch(url, init);
    } catch {
        throw new ApiError('Could not reach the server. Check your connection and try again.', 0);
    }

    if (res.status === 401) {
        const next = encodeURIComponent(window.location.pathname + window.location.search);
        window.location.href = `/login?next=${next}`;
        throw new ApiError('Your session has ended. Redirecting to sign in…', 401);
    }

    if (res.status === 204) {
        return undefined as T;
    }

    const contentType = res.headers.get('content-type') ?? '';
    let payload: unknown = null;
    if (contentType.includes('application/json')) {
        try {
            payload = await res.json();
        } catch {
            payload = null;
        }
    }

    if (!res.ok) {
        let message = defaultMessage(res.status);
        if (payload && typeof payload === 'object' && 'error' in payload) {
            const raw = (payload as { error?: unknown }).error;
            if (typeof raw === 'string' && raw.trim() !== '') message = raw;
        }
        throw new ApiError(message, res.status);
    }

    return payload as T;
}
