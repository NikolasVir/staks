import { ChangeDetectionStrategy, Component, inject, signal } from '@angular/core';
import { HttpErrorResponse } from '@angular/common/http';
import { FormBuilder, ReactiveFormsModule, Validators } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { AuthService } from '../../core/auth/auth.service';

@Component({
  selector: 'app-login',
  imports: [ReactiveFormsModule, MatButtonModule],
  templateUrl: './login.html',
  styleUrl: './login.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class Login {
  protected readonly auth = inject(AuthService);
  private readonly fb = inject(FormBuilder);

  protected readonly submitted = signal(false);
  protected readonly busy = signal(false);
  protected readonly errorMsg = signal<string | null>(null);

  protected readonly form = this.fb.nonNullable.group({
    username: [''],
    password: ['', [Validators.required]],
    confirmPassword: [''],
  });

  protected async submit(): Promise<void> {
    this.submitted.set(true);
    this.errorMsg.set(null);
    if (this.form.invalid || this.busy()) return;

    const { username, password, confirmPassword } = this.form.getRawValue();
    if (this.auth.setupRequired()) {
      if (password.length < 8) {
        this.errorMsg.set('Password must be at least 8 characters');
        return;
      }
      if (password !== confirmPassword) {
        this.errorMsg.set('Passwords do not match');
        return;
      }
    }

    this.busy.set(true);
    try {
      if (this.auth.setupRequired()) {
        await this.auth.setup(username.trim() || 'admin', password);
      } else {
        await this.auth.login(password);
      }
    } catch (err) {
      if (err instanceof HttpErrorResponse && err.error?.error) {
        this.errorMsg.set(String(err.error.error));
      } else {
        this.errorMsg.set('Authentication failed');
      }
    } finally {
      this.busy.set(false);
    }
  }
}
