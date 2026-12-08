<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class OffboardingResponseNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\OffboardingResponse::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\OffboardingResponse::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\OffboardingResponse();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('$schema', $data) && $data['$schema'] !== null) {
            $object->setDollarSchema($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
        }
        if (\array_key_exists('announcedAt', $data) && $data['announcedAt'] !== null) {
            $date = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['announcedAt']);
            if (false === $date) {
                if (is_string($data['announcedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['announcedAt'])) {
                    try {
                        $date = new \DateTime($data['announcedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['announcedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['announcedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setAnnouncedAt($date);
        }
        elseif (\array_key_exists('announcedAt', $data) && $data['announcedAt'] === null) {
            $object->setAnnouncedAt(null);
        }
        if (\array_key_exists('announcedBy', $data) && $data['announcedBy'] !== null) {
            $object->setAnnouncedBy($data['announcedBy']);
        }
        elseif (\array_key_exists('announcedBy', $data) && $data['announcedBy'] === null) {
            $object->setAnnouncedBy(null);
        }
        if (\array_key_exists('applicationCode', $data) && $data['applicationCode'] !== null) {
            $object->setApplicationCode($data['applicationCode']);
        }
        elseif (\array_key_exists('applicationCode', $data) && $data['applicationCode'] === null) {
            $object->setApplicationCode(null);
        }
        if (\array_key_exists('applicationId', $data) && $data['applicationId'] !== null) {
            $object->setApplicationId($data['applicationId']);
        }
        elseif (\array_key_exists('applicationId', $data) && $data['applicationId'] === null) {
            $object->setApplicationId(null);
        }
        if (\array_key_exists('cancelledAt', $data) && $data['cancelledAt'] !== null) {
            $date_1 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['cancelledAt']);
            if (false === $date_1) {
                if (is_string($data['cancelledAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['cancelledAt'])) {
                    try {
                        $date_1 = new \DateTime($data['cancelledAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['cancelledAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['cancelledAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setCancelledAt($date_1);
        }
        elseif (\array_key_exists('cancelledAt', $data) && $data['cancelledAt'] === null) {
            $object->setCancelledAt(null);
        }
        if (\array_key_exists('cancelledBy', $data) && $data['cancelledBy'] !== null) {
            $object->setCancelledBy($data['cancelledBy']);
        }
        elseif (\array_key_exists('cancelledBy', $data) && $data['cancelledBy'] === null) {
            $object->setCancelledBy(null);
        }
        if (\array_key_exists('claimedAt', $data) && $data['claimedAt'] !== null) {
            $date_2 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['claimedAt']);
            if (false === $date_2) {
                if (is_string($data['claimedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['claimedAt'])) {
                    try {
                        $date_2 = new \DateTime($data['claimedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['claimedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['claimedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setClaimedAt($date_2);
        }
        elseif (\array_key_exists('claimedAt', $data) && $data['claimedAt'] === null) {
            $object->setClaimedAt(null);
        }
        if (\array_key_exists('clientId', $data) && $data['clientId'] !== null) {
            $object->setClientId($data['clientId']);
        }
        elseif (\array_key_exists('clientId', $data) && $data['clientId'] === null) {
            $object->setClientId(null);
        }
        if (\array_key_exists('entitlementRemovedAt', $data) && $data['entitlementRemovedAt'] !== null) {
            $date_3 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['entitlementRemovedAt']);
            if (false === $date_3) {
                if (is_string($data['entitlementRemovedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['entitlementRemovedAt'])) {
                    try {
                        $date_3 = new \DateTime($data['entitlementRemovedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['entitlementRemovedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['entitlementRemovedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setEntitlementRemovedAt($date_3);
        }
        elseif (\array_key_exists('entitlementRemovedAt', $data) && $data['entitlementRemovedAt'] === null) {
            $object->setEntitlementRemovedAt(null);
        }
        if (\array_key_exists('id', $data) && $data['id'] !== null) {
            $object->setId($data['id']);
        }
        elseif (\array_key_exists('id', $data) && $data['id'] === null) {
            $object->setId(null);
        }
        if (\array_key_exists('keyDestroyedAt', $data) && $data['keyDestroyedAt'] !== null) {
            $date_4 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['keyDestroyedAt']);
            if (false === $date_4) {
                if (is_string($data['keyDestroyedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['keyDestroyedAt'])) {
                    try {
                        $date_4 = new \DateTime($data['keyDestroyedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['keyDestroyedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['keyDestroyedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setKeyDestroyedAt($date_4);
        }
        elseif (\array_key_exists('keyDestroyedAt', $data) && $data['keyDestroyedAt'] === null) {
            $object->setKeyDestroyedAt(null);
        }
        if (\array_key_exists('noCopyAfter', $data) && $data['noCopyAfter'] !== null) {
            $date_5 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['noCopyAfter']);
            if (false === $date_5) {
                if (is_string($data['noCopyAfter']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['noCopyAfter'])) {
                    try {
                        $date_5 = new \DateTime($data['noCopyAfter']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['noCopyAfter'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['noCopyAfter'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setNoCopyAfter($date_5);
        }
        elseif (\array_key_exists('noCopyAfter', $data) && $data['noCopyAfter'] === null) {
            $object->setNoCopyAfter(null);
        }
        if (\array_key_exists('offboardDate', $data) && $data['offboardDate'] !== null) {
            $date_6 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['offboardDate']);
            if (false === $date_6) {
                if (is_string($data['offboardDate']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['offboardDate'])) {
                    try {
                        $date_6 = new \DateTime($data['offboardDate']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['offboardDate'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['offboardDate'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setOffboardDate($date_6);
        }
        elseif (\array_key_exists('offboardDate', $data) && $data['offboardDate'] === null) {
            $object->setOffboardDate(null);
        }
        if (\array_key_exists('purgeStartedAt', $data) && $data['purgeStartedAt'] !== null) {
            $date_7 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['purgeStartedAt']);
            if (false === $date_7) {
                if (is_string($data['purgeStartedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['purgeStartedAt'])) {
                    try {
                        $date_7 = new \DateTime($data['purgeStartedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgeStartedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgeStartedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setPurgeStartedAt($date_7);
        }
        elseif (\array_key_exists('purgeStartedAt', $data) && $data['purgeStartedAt'] === null) {
            $object->setPurgeStartedAt(null);
        }
        if (\array_key_exists('purgedAt', $data) && $data['purgedAt'] !== null) {
            $date_8 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['purgedAt']);
            if (false === $date_8) {
                if (is_string($data['purgedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['purgedAt'])) {
                    try {
                        $date_8 = new \DateTime($data['purgedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setPurgedAt($date_8);
        }
        elseif (\array_key_exists('purgedAt', $data) && $data['purgedAt'] === null) {
            $object->setPurgedAt(null);
        }
        if (\array_key_exists('reportedAt', $data) && $data['reportedAt'] !== null) {
            $date_9 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['reportedAt']);
            if (false === $date_9) {
                if (is_string($data['reportedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['reportedAt'])) {
                    try {
                        $date_9 = new \DateTime($data['reportedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['reportedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['reportedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setReportedAt($date_9);
        }
        elseif (\array_key_exists('reportedAt', $data) && $data['reportedAt'] === null) {
            $object->setReportedAt(null);
        }
        if (\array_key_exists('status', $data) && $data['status'] !== null) {
            $object->setStatus($data['status']);
        }
        elseif (\array_key_exists('status', $data) && $data['status'] === null) {
            $object->setStatus(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['announcedAt'] = $data->getAnnouncedAt()->format('Y-m-d\TH:i:sP');
        if ($data->isInitialized('announcedBy') && null !== $data->getAnnouncedBy()) {
            $dataArray['announcedBy'] = $data->getAnnouncedBy();
        }
        if ($data->isInitialized('applicationCode') && null !== $data->getApplicationCode()) {
            $dataArray['applicationCode'] = $data->getApplicationCode();
        }
        $dataArray['applicationId'] = $data->getApplicationId();
        if ($data->isInitialized('cancelledAt') && null !== $data->getCancelledAt()) {
            $dataArray['cancelledAt'] = $data->getCancelledAt()->format('Y-m-d\TH:i:sP');
        }
        if ($data->isInitialized('cancelledBy') && null !== $data->getCancelledBy()) {
            $dataArray['cancelledBy'] = $data->getCancelledBy();
        }
        if ($data->isInitialized('claimedAt') && null !== $data->getClaimedAt()) {
            $dataArray['claimedAt'] = $data->getClaimedAt()->format('Y-m-d\TH:i:sP');
        }
        $dataArray['clientId'] = $data->getClientId();
        if ($data->isInitialized('entitlementRemovedAt') && null !== $data->getEntitlementRemovedAt()) {
            $dataArray['entitlementRemovedAt'] = $data->getEntitlementRemovedAt()->format('Y-m-d\TH:i:sP');
        }
        $dataArray['id'] = $data->getId();
        if ($data->isInitialized('keyDestroyedAt') && null !== $data->getKeyDestroyedAt()) {
            $dataArray['keyDestroyedAt'] = $data->getKeyDestroyedAt()->format('Y-m-d\TH:i:sP');
        }
        if ($data->isInitialized('noCopyAfter') && null !== $data->getNoCopyAfter()) {
            $dataArray['noCopyAfter'] = $data->getNoCopyAfter()->format('Y-m-d\TH:i:sP');
        }
        $dataArray['offboardDate'] = $data->getOffboardDate()->format('Y-m-d\TH:i:sP');
        if ($data->isInitialized('purgeStartedAt') && null !== $data->getPurgeStartedAt()) {
            $dataArray['purgeStartedAt'] = $data->getPurgeStartedAt()->format('Y-m-d\TH:i:sP');
        }
        if ($data->isInitialized('purgedAt') && null !== $data->getPurgedAt()) {
            $dataArray['purgedAt'] = $data->getPurgedAt()->format('Y-m-d\TH:i:sP');
        }
        if ($data->isInitialized('reportedAt') && null !== $data->getReportedAt()) {
            $dataArray['reportedAt'] = $data->getReportedAt()->format('Y-m-d\TH:i:sP');
        }
        $dataArray['status'] = $data->getStatus();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\OffboardingResponse::class => false];
    }
}