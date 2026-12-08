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
class ReportOffboardingRequestNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\ReportOffboardingRequest::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\ReportOffboardingRequest::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\ReportOffboardingRequest();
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
            unset($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
            unset($data['$schema']);
        }
        if (\array_key_exists('keyDestroyedAt', $data) && $data['keyDestroyedAt'] !== null) {
            $date = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['keyDestroyedAt']);
            if (false === $date) {
                if (is_string($data['keyDestroyedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['keyDestroyedAt'])) {
                    try {
                        $date = new \DateTime($data['keyDestroyedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['keyDestroyedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['keyDestroyedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setKeyDestroyedAt($date);
            unset($data['keyDestroyedAt']);
        }
        elseif (\array_key_exists('keyDestroyedAt', $data) && $data['keyDestroyedAt'] === null) {
            $object->setKeyDestroyedAt(null);
            unset($data['keyDestroyedAt']);
        }
        if (\array_key_exists('noCopyAfter', $data) && $data['noCopyAfter'] !== null) {
            $date_1 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['noCopyAfter']);
            if (false === $date_1) {
                if (is_string($data['noCopyAfter']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['noCopyAfter'])) {
                    try {
                        $date_1 = new \DateTime($data['noCopyAfter']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['noCopyAfter'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['noCopyAfter'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setNoCopyAfter($date_1);
            unset($data['noCopyAfter']);
        }
        elseif (\array_key_exists('noCopyAfter', $data) && $data['noCopyAfter'] === null) {
            $object->setNoCopyAfter(null);
            unset($data['noCopyAfter']);
        }
        if (\array_key_exists('purgeStartedAt', $data) && $data['purgeStartedAt'] !== null) {
            $date_2 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['purgeStartedAt']);
            if (false === $date_2) {
                if (is_string($data['purgeStartedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['purgeStartedAt'])) {
                    try {
                        $date_2 = new \DateTime($data['purgeStartedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgeStartedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgeStartedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setPurgeStartedAt($date_2);
            unset($data['purgeStartedAt']);
        }
        elseif (\array_key_exists('purgeStartedAt', $data) && $data['purgeStartedAt'] === null) {
            $object->setPurgeStartedAt(null);
            unset($data['purgeStartedAt']);
        }
        if (\array_key_exists('purgedAt', $data) && $data['purgedAt'] !== null) {
            $date_3 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['purgedAt']);
            if (false === $date_3) {
                if (is_string($data['purgedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['purgedAt'])) {
                    try {
                        $date_3 = new \DateTime($data['purgedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['purgedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setPurgedAt($date_3);
            unset($data['purgedAt']);
        }
        elseif (\array_key_exists('purgedAt', $data) && $data['purgedAt'] === null) {
            $object->setPurgedAt(null);
            unset($data['purgedAt']);
        }
        foreach ($data as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $object[$key] = $value;
            }
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        if ($data->isInitialized('keyDestroyedAt') && null !== $data->getKeyDestroyedAt()) {
            $dataArray['keyDestroyedAt'] = $data->getKeyDestroyedAt()->format('Y-m-d\TH:i:sP');
        }
        $dataArray['noCopyAfter'] = $data->getNoCopyAfter()->format('Y-m-d\TH:i:sP');
        $dataArray['purgeStartedAt'] = $data->getPurgeStartedAt()->format('Y-m-d\TH:i:sP');
        $dataArray['purgedAt'] = $data->getPurgedAt()->format('Y-m-d\TH:i:sP');
        foreach ($data->additionalPropertyEntries() as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $dataArray[$key] = $value;
            }
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\ReportOffboardingRequest::class => false];
    }
}