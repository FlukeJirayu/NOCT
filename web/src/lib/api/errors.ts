import type { components } from './schema';
import { t } from '#lib/strings.js';

type Problem = components['schemas']['Problem'];

export type FormErrors = {
	form?: string;
	username?: string;
	password?: string;
	confirm?: string;
	setupToken?: string;
};

// The server refused a password or key because it did not arrive over https.
export const isHttpsRequired = (problem: Problem | undefined) =>
	problem?.type === 'urn:noct:https-required';

// Maps a failed auth request to form messages. Field names follow the API's 422 `errors[].field`.
export function credentialErrors(res: Response, problem: Problem | undefined): FormErrors {
	if (isHttpsRequired(problem)) return { form: t.errors.httpsRequired };
	switch (res.status) {
		case 401:
			return { form: t.errors.invalidCredentials };
		case 403:
			return { setupToken: t.errors.setupTokenWrong };
		case 409:
			return { form: t.errors.setupDone };
		case 429:
			return { form: t.errors.tooManyAttempts(Number(res.headers.get('Retry-After')) || 60) };
		case 422: {
			const fields = new Set(problem?.errors?.map((e) => e.field));
			return {
				username: fields.has('username') ? t.errors.usernameLength : undefined,
				password: fields.has('password') ? t.errors.passwordLength : undefined,
				setupToken: fields.has('setupToken') ? t.errors.setupTokenMissing : undefined
			};
		}
		default:
			return { form: t.errors.unknown };
	}
}
