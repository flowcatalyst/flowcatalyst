<?php

declare(strict_types=1);

namespace FlowCatalyst\Enums;

enum ConnectionStatus: string
{
    /**
     * Connection is active and can be used for dispatching.
     */
    case ACTIVE = 'ACTIVE';

    /**
     * Connection is paused (held): jobs for its subscriptions are still
     * created and wait, pending, until it is activated.
     */
    case PAUSED = 'PAUSED';

    /**
     * Connection is disabled (off): its subscriptions create no jobs, and a
     * new dispatch job naming it is refused (409 CONNECTION_DISABLED). Jobs
     * already pending stay held.
     */
    case DISABLED = 'DISABLED';
}
